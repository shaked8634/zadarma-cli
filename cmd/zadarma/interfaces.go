package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	zadarma "github.com/zadarma/zadarma-cli"
	"github.com/zadarma/zadarma-cli/internal/client"
)

func isOfflineCommand(cmd *cobra.Command) bool {
	if cmd.CommandPath() == "zadarma-cli sms inbox list" || cmd.CommandPath() == "zadarma-cli sms inbox show" {
		return true
	}
	for cmd.Parent() != nil && cmd.Parent() != cmd.Root() {
		cmd = cmd.Parent()
	}
	if cmd.Parent() == nil {
		return false
	}
	switch cmd.Name() {
	case "skill", "doctor", "completion", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
		return true
	}
	return false
}

func isVoiceCommand(cmd *cobra.Command) bool {
	for cmd != nil {
		if cmd.Name() == "voice" {
			return true
		}
		cmd = cmd.Parent()
	}
	return false
}

// Cobra's completion parent defaults to printing help even for unsupported shells.
func configureCompletion(root *cobra.Command) {
	root.InitDefaultCompletionCmd()
	for _, cmd := range root.Commands() {
		if cmd.Name() != "completion" {
			continue
		}
		cmd.Args = func(_ *cobra.Command, args []string) error {
			if len(args) != 0 {
				return fmt.Errorf("unsupported completion shell; choose bash, zsh, fish, or powershell")
			}
			return nil
		}
		cmd.RunE = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
		return
	}
}

func resolveCredentials(key, secret string) (string, string) {
	if key == "" {
		key = os.Getenv("ZADARMA_API_KEY")
	}
	if secret == "" {
		secret = os.Getenv("ZADARMA_API_SECRET")
	}
	return key, secret
}

// resolveSIPCredentials keeps SIP registration credentials separate from REST credentials.
func resolveSIPCredentials(user, password string) (string, string) {
	if user == "" {
		user = os.Getenv("ZADARMA_SIP_USER")
	}
	if password == "" {
		password = os.Getenv("ZADARMA_SIP_PASSWORD")
	}
	return user, password
}

func newSkillCmd() *cobra.Command {
	return &cobra.Command{
		Use: "skill", Short: "Print the standalone agent skill", Args: cobra.NoArgs,
		Example: "  zadarma-cli skill > SKILL.md",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := io.WriteString(cmd.OutOrStdout(), zadarma.AgentSkill)
			if err != nil {
				return &client.SourceError{Kind: client.ErrorRuntime, Err: err}
			}
			return nil
		},
	}
}

type doctorCheck struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

func newDoctorCmd(probe func(context.Context, string, string) error) *cobra.Command {
	var online bool
	cmd := &cobra.Command{
		Use: "doctor", Short: "Check credentials and optionally verify API access", Args: cobra.NoArgs,
		Long:    "Check credential presence locally. With --online, also send a read-only balance request (five-second deadline). Failed checks exit nonzero. No changes are made.",
		Example: "  zadarma-cli doctor --output json\n  zadarma-cli doctor --online --output json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			key, secret := resolveCredentials(apiKey, apiSecret)
			creds := doctorCheck{"credentials", "passed", "API key and secret are configured; use --online to verify them"}
			api := doctorCheck{"api", "skipped", "Pass --online to run a read-only balance request"}
			var checkErr error
			dry, _ := cmd.Flags().GetBool("dry-run")
			switch {
			case dry:
				creds = doctorCheck{"credentials", "skipped", "Dry run does not require credentials"}
				api.Message = "Dry run: no request sent"
				if online {
					api.Message = "Dry run: would send GET /v1/info/balance/; no request sent"
				}
			case key == "" || secret == "":
				creds.Status, creds.Message = "failed", "Set ZADARMA_API_KEY and ZADARMA_API_SECRET or pass --key and --secret"
				api.Message = "Configure credentials before checking API access"
				checkErr = fmt.Errorf("doctor: missing API credentials")
			case online:
				ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Second)
				defer cancel()
				if err := probe(ctx, key, secret); err != nil {
					_, kind := classify(err)
					api.Status = "failed"
					switch client.ErrorKind(kind) {
					case client.ErrorProvider:
						api.Message = "Zadarma rejected the request; check credentials and API endpoint"
					case client.ErrorRateLimit:
						api.Message = "Zadarma rate limit reached; back off before retrying"
					default:
						kind = string(client.ErrorRuntime)
						api.Message = "Could not complete the API check; verify network connectivity and try again"
					}
					checkErr = &client.SourceError{Kind: client.ErrorKind(kind), Err: fmt.Errorf("doctor: %s", api.Message)}
				} else {
					api.Status, api.Message = "passed", "Read-only balance request succeeded"
				}
			}
			checks := []doctorCheck{creds, api}
			var err error
			if outputFormat == "json" {
				err = json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"checks": checks})
			} else {
				for _, check := range checks {
					if _, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s — %s\n", check.Name, check.Status, check.Message); err != nil {
						break
					}
				}
			}
			if err != nil {
				return &client.SourceError{Kind: client.ErrorRuntime, Err: err}
			}
			return checkErr
		},
	}
	cmd.Flags().BoolVar(&online, "online", false, "Verify API access with a read-only balance request")
	return cmd
}

func addHelpExamples(root *cobra.Command) {
	root.Example = "  zadarma-cli balance --dry-run --output json\n  zadarma-cli skill > SKILL.md\n  zadarma-cli doctor --output json"
	for _, example := range []string{
		"balance --dry-run --output json",
		"sip list --dry-run",
		"sip info 123456 --dry-run",
		"sip caller-id --id 123456 --number 14155551234 --dry-run",
		"phone list --dry-run",
		"phone countries --dry-run",
		"phone country IL --dry-run",
		"phone number 14155551234 --dry-run",
		"sms send --phone 14155559999 --message Hello --dry-run",
		"sms senders --phones 14155559999 --dry-run",
		"sms listen --dry-run",
		"sms set-webhook https://example.com/sms --dry-run",
		"sms get-webhook --dry-run",
		"pbx info --dry-run",
		"statistics --dry-run",
	} {
		cmd, _, err := root.Find(strings.Fields(example))
		if err != nil || cmd == root {
			continue
		}
		line := "  zadarma-cli " + example
		cmd.Example = line
		if parent := cmd.Parent(); parent != root && parent.Example == "" {
			parent.Example = line
		}
	}
}
