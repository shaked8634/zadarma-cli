package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/zadarma/zadarma-cli/internal/client"
	"github.com/zadarma/zadarma-cli/internal/commands"
)

var Version = "dev"
var encodedInput = regexp.MustCompile(`%[0-9a-fA-F]{2}`)

var (
	apiKey       string
	apiSecret    string
	sipUser      string
	sipPassword  string
	outputFormat string
	debug        bool
	sandbox      bool
)

func main() {
	rootCmd := &cobra.Command{
		Use:     "zadarma-cli",
		Short:   "Zadarma VoIP API command-line client",
		Long:    "zadarma-cli - A CLI tool for interacting with the Zadarma VoIP API",
		Version: Version,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if outputFormat != "text" && outputFormat != "json" {
				return fmt.Errorf("--output must be text or json")
			}
			if err := validateCLIInputs(cmd, args); err != nil {
				return err
			}
			sipUser, sipPassword = resolveSIPCredentials(sipUser, sipPassword)
			if isOfflineCommand(cmd) {
				return nil
			}
			if isVoiceCommand(cmd) {
				return nil
			}
			if dryRun, _ := cmd.Root().PersistentFlags().GetBool("dry-run"); dryRun {
				return nil
			}
			apiKey, apiSecret = resolveCredentials(apiKey, apiSecret)
			if apiKey == "" || apiSecret == "" {
				return fmt.Errorf("missing API credentials: set ZADARMA_API_KEY and ZADARMA_API_SECRET or pass --key and --secret")
			}
			return nil
		},
		// The executable boundary owns all error output and exit status mapping.
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	rootCmd.Flags().BoolP("version", "v", false, "Print the CLI version")
	rootCmd.SetVersionTemplate("{{.Version}}\n")
	rootCmd.PersistentFlags().StringVarP(&apiKey, "key", "k", "", "Zadarma API key")
	rootCmd.PersistentFlags().StringVarP(&apiSecret, "secret", "s", "", "Zadarma API secret")
	rootCmd.PersistentFlags().StringVar(&sipUser, "sip-user", "", "SIP login for voice registration (or ZADARMA_SIP_USER)")
	rootCmd.PersistentFlags().StringVar(&sipPassword, "sip-password", "", "SIP password for voice registration (or ZADARMA_SIP_PASSWORD)")
	rootCmd.PersistentFlags().StringVarP(&outputFormat, "output", "o", "text", "Output format (text|json)")
	rootCmd.PersistentFlags().BoolVarP(&debug, "debug", "d", false, "Enable debug output")
	rootCmd.PersistentFlags().Bool("dry-run", false, "Validate locally and print the request without network calls")
	rootCmd.PersistentFlags().BoolVarP(&sandbox, "sandbox", "z", false, "Use sandbox API (api-sandbox.zadarma.com)")

	// Hide the explicit 'help' subcommand (users can still use --help)
	rootCmd.SetHelpCommand(&cobra.Command{Hidden: true})

	clientFactory := func() *client.Client {
		return client.NewClient(apiKey, apiSecret, debug, sandbox)
	}

	rootCmd.AddCommand(commands.NewBalanceCmd(clientFactory))
	rootCmd.AddCommand(commands.NewSIPCmd(clientFactory))
	rootCmd.AddCommand(commands.NewPhoneCmd(clientFactory))
	rootCmd.AddCommand(commands.NewSMSCmd(func(ctx context.Context) commands.SMSClient {
		return clientFactory().WithContext(ctx)
	}))
	rootCmd.AddCommand(commands.NewPBXCmd(clientFactory))
	rootCmd.AddCommand(commands.NewStatisticsCmd(clientFactory))
	rootCmd.AddCommand(commands.NewVoiceCmd(func() (string, string) { return sipUser, sipPassword }))
	rootCmd.AddCommand(newSkillCmd(), newDoctorCmd(func(ctx context.Context, key, secret string) error {
		_, _, err := client.NewClient(key, secret, false, sandbox).WithContext(ctx).GetBalance()
		return err
	}))
	configureCompletion(rootCmd)
	addHelpExamples(rootCmd)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := rootCmd.ExecuteContext(ctx); err != nil {
		code := writeCLIError(os.Stderr, outputFormat, err)
		os.Exit(code)
	}
}

func validateCLIInputs(cmd *cobra.Command, args []string) error {
	check := func(name, value string) error {
		for _, r := range value {
			if r < 0x20 {
				return fmt.Errorf("%s contains a control character", name)
			}
		}
		if encodedInput.MatchString(value) {
			return fmt.Errorf("%s contains a percent-encoded sequence", name)
		}
		return nil
	}
	var inputErr error
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		if inputErr != nil || f.Value.Type() != "string" || f.Name == "key" || f.Name == "secret" || f.Name == "sip-password" || !f.Changed {
			return
		}
		v := f.Value.String()
		inputErr = check(f.Name, v)
		if inputErr == nil && (f.Name == "id" || f.Name == "pbx-id") && strings.ContainsAny(v, "?#") {
			inputErr = fmt.Errorf("%s must not contain ? or #", f.Name)
		}
	})
	if inputErr != nil {
		return inputErr
	}
	for _, arg := range args {
		if err := check("argument", arg); err != nil {
			return err
		}
	}
	return nil
}

func classify(err error) (int, string) {
	var source *client.SourceError
	if errors.As(err, &source) {
		switch source.Kind {
		case client.ErrorRuntime:
			return 2, string(client.ErrorRuntime)
		case client.ErrorProvider:
			return 3, string(client.ErrorProvider)
		case client.ErrorRateLimit:
			return 4, string(client.ErrorRateLimit)
		default:
			return 1, string(client.ErrorUsage)
		}
	}
	var nerr net.Error
	if errors.As(err, &nerr) {
		return 2, "runtime"
	}
	return 1, "usage"
}

func writeCLIError(w io.Writer, output string, err error) int {
	code, kind := classify(err)
	if output == "json" {
		_ = json.NewEncoder(w).Encode(map[string]string{"error_type": kind, "message": err.Error()})
	} else {
		_, _ = fmt.Fprintf(w, "Error: %v\n", err)
	}
	return code
}
