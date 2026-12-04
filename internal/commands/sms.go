package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zadarma/zadarma-cli/internal/client"
	"github.com/zadarma/zadarma-cli/internal/inbox"
)

// IncomingSMS represents a received SMS from Zadarma webhook
type IncomingSMS struct {
	Event     string `json:"event"`
	CallerID  string `json:"caller_id"`
	CallerDid string `json:"caller_did"`
	Text      string `json:"text"`
	Timestamp string `json:"timestamp,omitempty"`
}

// NewSMSCmd creates the 'sms' command group.
func NewSMSCmd(factory SMSClientFactory) *cobra.Command {
	var phoneNumber string
	var message string
	var sender string
	var language string
	var phones string
	defaultInboxDB := os.Getenv("ZADARMA_SMS_INBOX_DB")

	cmd := &cobra.Command{
		Use:   "sms",
		Short: "Send SMS messages and listen for incoming webhooks",
		Long:  "Send SMS messages, read the optional durable local SMS inbox, and manage the account-wide shared webhook.",
		// Do not show Cobra usage when runtime/API errors occur; usage should be shown only for CLI syntax errors
		SilenceUsage: true,
	}

	sendCmd := &cobra.Command{
		Use:   "send",
		Short: "Send an SMS message",
		RunE: func(cmd *cobra.Command, args []string) error {
			jsonOutput, _ := cmd.Flags().GetBool("json")
			if !jsonOutput {
				if jb, _ := cmd.Root().PersistentFlags().GetBool("json"); jb {
					jsonOutput = true
				}
				of, _ := cmd.Root().PersistentFlags().GetString("output")
				jsonOutput = jsonOutput || of == "json"
			}

			if phoneNumber == "" || message == "" {
				return failCmd(cmd, fmt.Errorf("--phone and --message are required"))
			}
			if err := validateString("phone", phoneNumber); err != nil {
				return failCmd(cmd, err)
			}
			if err := validateString("message", message); err != nil {
				return failCmd(cmd, err)
			}
			if err := validateString("sender", sender); err != nil {
				return failCmd(cmd, err)
			}
			if err := validateString("language", language); err != nil {
				return failCmd(cmd, err)
			}
			if dryRun(cmd) {
				params := map[string]string{"number": phoneNumber, "message": message}
				if sender != "" {
					params["sender"] = sender
				}
				if language != "" {
					params["language"] = language
				}
				return printPreview(cmd, map[string]any{"method": "POST", "path": "/v1/sms/send/", "parameters": params, "side_effect": "send SMS"})
			}

			c := factory(cmd.Context())

			result, err := c.SendSMSWithLanguage(phoneNumber, message, sender, language)
			if err != nil {
				return failCmd(cmd, err)
			}

			if jsonOutput {
				out, _ := json.MarshalIndent(result, "", "  ")
				fmt.Println(string(out))
			} else {
				// Show useful fields from the full response
				fmt.Printf("Outcome: %v\nAccepted recipients: %v\nDenied recipients: %v\n", result["outcome"], result["accepted_recipients"], result["denied_recipients"])
				if denied, ok := result["denied_numbers"].([]interface{}); ok {
					for _, item := range denied {
						if row, ok := item.(map[string]interface{}); ok {
							fmt.Printf("Denied %v: %v\n", row["number"], row["message"])
						}
					}
				}
				if cost, ok := result["cost"].(float64); ok {
					currency, _ := result["currency"].(string)
					fmt.Printf("Cost: %.2f %s\n", cost, currency)
				}
				if det, ok := result["sms_detalization"].([]interface{}); ok && len(det) > 0 {
					if det0, ok := det[0].(map[string]interface{}); ok {
						if parts, ok := det0["parts"].(float64); ok {
							fmt.Printf("Parts: %.0f\n", parts)
						}
						if msg, ok := det0["message"].(string); ok {
							fmt.Printf("Message: %s\n", msg)
						}
					}
				}
			}
			return nil
		},
	}

	sendCmd.Flags().StringVar(&phoneNumber, "phone", "", "Recipient phone number")
	sendCmd.Flags().StringVar(&message, "message", "", "Message text")
	sendCmd.Flags().StringVar(&sender, "sender", "", "SMS sender (virtual number or text)")
	sendCmd.Flags().StringVar(&language, "language", "", "SMS template language")

	var templateLanguage string
	var templateSkip, templateLimit int
	templatesCmd := &cobra.Command{Use: "templates", Short: "List SMS templates", RunE: func(cmd *cobra.Command, args []string) error {
		if err := validateString("language", templateLanguage); err != nil {
			return failCmd(cmd, err)
		}
		if templateSkip < 0 {
			return failCmd(cmd, fmt.Errorf("--skip must be 0 or greater"))
		}
		if templateLimit < 1 || templateLimit > 1000 {
			return failCmd(cmd, fmt.Errorf("--limit must be from 1 to 1000"))
		}
		if dryRun(cmd) {
			params := map[string]string{"skip": fmt.Sprint(templateSkip), "limit": fmt.Sprint(templateLimit)}
			if templateLanguage != "" {
				params["language"] = templateLanguage
			}
			return printPreview(cmd, map[string]any{"method": "GET", "path": "/v1/sms/templates/", "parameters": params, "side_effect": "read-only request; no state change"})
		}
		result, err := factory(cmd.Context()).GetSMSTemplates(templateLanguage, templateSkip, templateLimit)
		if err != nil {
			return failCmd(cmd, err)
		}
		out, _ := json.MarshalIndent(result, "", "  ")
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(out))
		return nil
	}}
	templatesCmd.Flags().StringVar(&templateLanguage, "language", "", "Template language")
	templatesCmd.Flags().IntVar(&templateSkip, "skip", 0, "0-based number of templates to skip")
	templatesCmd.Flags().IntVar(&templateLimit, "limit", 25, "Number of templates to return (1-1000)")

	sendersCmd := &cobra.Command{
		Use:   "senders [phones]",
		Short: "Get valid SMS senders for given phone numbers",
		Long:  "Get valid SMS senders for a comma-separated list of phone numbers or pass them as positional arguments",
		RunE: func(cmd *cobra.Command, args []string) error {
			jsonOutput, _ := cmd.Flags().GetBool("json")
			if !jsonOutput {
				if jb, _ := cmd.Root().PersistentFlags().GetBool("json"); jb {
					jsonOutput = true
				}
				of, _ := cmd.Root().PersistentFlags().GetString("output")
				jsonOutput = jsonOutput || of == "json"
			}

			// If positional args provided, join them into phones
			if len(args) > 0 {
				phones = strings.Join(args, ",")
			}

			if phones == "" {
				return failCmd(cmd, fmt.Errorf("--phones is required (or pass phone numbers as args)"))
			}
			if err := validateString("phones", phones); err != nil {
				return failCmd(cmd, err)
			}
			if dryRun(cmd) {
				return printPreview(cmd, map[string]any{"method": "GET", "path": "/v1/sms/senderid/", "parameters": map[string]string{"phones": phones}, "side_effect": "read-only request; no state change"})
			}

			c := factory(cmd.Context())

			result, err := c.GetSMSSenders(phones)
			if err != nil {
				return failCmd(cmd, err)
			}

			if jsonOutput {
				out, _ := json.MarshalIndent(result, "", "  ")
				fmt.Println(string(out))
			} else {
				if len(result) == 0 {
					fmt.Println("No senders found.")
					return nil
				}
				// Determine if any sender has a non-empty type
				hasType := false
				for _, s := range result {
					if t, ok := s["type"]; ok && t != nil && fmt.Sprint(t) != "" {
						hasType = true
						break
					}
				}
				if hasType {
					fmt.Printf("%-20s | %-15s\n", "Sender", "Type")
					fmt.Println("---------------------------------------")
					for _, s := range result {
						fmt.Printf("%-20v | %-15v\n", s["sender_id"], s["type"])
					}
				} else {
					// Single column list
					for _, s := range result {
						fmt.Println(s["sender_id"])
					}
				}
			}
			return nil
		},
	}
	sendersCmd.Flags().StringVar(&phones, "phones", "", "Destination phone numbers (comma separated)")

	listenCmd := &cobra.Command{
		Use:   "listen",
		Short: "Listen for incoming SMS webhooks",
		Long: `Start a local HTTP server to receive incoming SMS webhooks from Zadarma.

If --webhook is provided:
  1. Start local HTTP server
  2. Register the webhook URL with Zadarma
  3. Wait for Zadarma validation (zd_echo)
  4. Continue listening for SMS

If no --webhook is provided:
  1. Check if a webhook is already configured
  2. If yes, start listening for SMS
  3. If no, exit with error

Examples:
  # With a webhook URL (requires tunnel like ngrok/localtunnel)
  zadarma-cli sms listen --webhook https://abc123.ngrok.io
  
  # Using existing webhook
  zadarma-cli sms listen
  
  # Custom port
  zadarma-cli sms listen --port 9000`,
		RunE: func(cmd *cobra.Command, args []string) error {
			jsonOutput := wantsJSON(cmd)
			port, _ := cmd.Flags().GetString("port")
			if port == "" {
				port = "8080"
			}
			if err := validatePort(port); err != nil {
				return failCmd(cmd, err)
			}

			webhookFlag, _ := cmd.Flags().GetString("webhook")
			inboxDB, _ := cmd.Flags().GetString("inbox-db")
			retentionDays, _ := cmd.Flags().GetInt("retention-days")
			if err := validateInboxOptions(inboxDB, retentionDays); err != nil {
				return failCmd(cmd, err)
			}
			if webhookFlag != "" {
				if err := validateString("webhook", webhookFlag); err != nil {
					return failCmd(cmd, err)
				}
				if err := client.ValidateWebhookURL(webhookFlag); err != nil {
					return failCmd(cmd, err)
				}
			}
			if dryRun(cmd) {
				if on, _ := cmd.Flags().GetBool("accept-other-hooks"); on {
					preview := listenerPreview(webhookFlag, inboxDB, retentionDays)
					preview["accept_other_hooks"] = "signed call_tracking, number_lookup and speech_recognition events are accepted and printed as {event,result}; enabled non-SMS hooks do not block setup"
					return printPreview(cmd, preview)
				}
				if webhookFlag != "" {
					if err := validateString("webhook", webhookFlag); err != nil {
						return failCmd(cmd, err)
					}
					if err := client.ValidateWebhookURL(webhookFlag); err != nil {
						return failCmd(cmd, err)
					}
					return printPreview(cmd, listenerPreview(webhookFlag, inboxDB, retentionDays))
				}
				return printPreview(cmd, listenerPreview("", inboxDB, retentionDays))
			}

			acceptOther, _ := cmd.Flags().GetBool("accept-other-hooks")
			c := factory(cmd.Context())
			return failCmd(cmd, runConfiguredListener(cmd.Context(), port, webhookFlag, c, jsonOutput, smsEchoTimeout, inboxDB, retentionDays, acceptOther))
		},
	}

	listenCmd.Flags().StringP("port", "p", "8080", "Port to listen on")
	listenCmd.Flags().StringP("webhook", "w", "", "Webhook URL to register before listening")
	listenCmd.Flags().String("inbox-db", defaultInboxDB, "Optional private SQLite inbox database (or ZADARMA_SMS_INBOX_DB)")
	listenCmd.Flags().Int("retention-days", 90, "Delete inbox messages older than this many days (0 keeps them indefinitely)")
	listenCmd.Flags().Bool("accept-other-hooks", false, "Also accept signed call_tracking, number_lookup and speech_recognition events and print them as {event,result} lines instead of refusing while those hooks are enabled")
	// Silence usage for listen command
	listenCmd.SilenceUsage = true

	setWebhookCmd := &cobra.Command{
		Use:   "set-webhook <WEBHOOK>",
		Short: "Set webhook URL and start listening for SMS",
		Long: `Register a webhook URL with Zadarma and immediately start listening for incoming SMS.

This command:
  1. Validates the webhook URL
  2. Registers it with Zadarma
  3. Enables SMS webhook notifications
  4. Starts listening on the specified port

The listener runs in the foreground. You can run other CLI commands in separate terminals.

Examples:
  # Using localtunnel
  zadarma-cli sms set-webhook https://my-tunnel.loca.lt
  
  # Using ngrok
  zadarma-cli sms set-webhook https://abc123.ngrok.io
  
  # Custom port
  zadarma-cli sms set-webhook https://my-tunnel.loca.lt --port 9000`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			jsonOutput := wantsJSON(cmd)
			webhookURL := args[0]
			if err := validateString("webhook URL", webhookURL); err != nil {
				return failCmd(cmd, err)
			}
			if err := client.ValidateWebhookURL(webhookURL); err != nil {
				return failCmd(cmd, err)
			}
			port, _ := cmd.Flags().GetString("port")
			if port == "" {
				port = "8080"
			}
			if err := validatePort(port); err != nil {
				return failCmd(cmd, err)
			}
			inboxDB, _ := cmd.Flags().GetString("inbox-db")
			retentionDays, _ := cmd.Flags().GetInt("retention-days")
			if err := validateInboxOptions(inboxDB, retentionDays); err != nil {
				return failCmd(cmd, err)
			}
			if dryRun(cmd) {
				return printPreview(cmd, listenerPreview(webhookURL, inboxDB, retentionDays))
			}

			c := factory(cmd.Context())
			return failCmd(cmd, runConfiguredSMSListener(cmd.Context(), port, webhookURL, c, jsonOutput, smsEchoTimeout, inboxDB, retentionDays))
		},
	}

	setWebhookCmd.Flags().StringP("port", "p", "8080", "Port to listen on")
	setWebhookCmd.Flags().String("inbox-db", defaultInboxDB, "Optional private SQLite inbox database (or ZADARMA_SMS_INBOX_DB)")
	setWebhookCmd.Flags().Int("retention-days", 90, "Delete inbox messages older than this many days (0 keeps them indefinitely)")
	// Silence usage for set-webhook command
	setWebhookCmd.SilenceUsage = true

	getWebhookCmd := &cobra.Command{
		Use:   "get-webhook",
		Short: "Get the current notification webhook URL",
		Long:  "Retrieves the currently configured webhook URL from Zadarma.",
		RunE: func(cmd *cobra.Command, args []string) error {
			jsonOutput := wantsJSON(cmd)
			if dryRun(cmd) {
				return printPreview(cmd, map[string]any{"method": "GET", "path": "/v1/pbx/webhooks/", "parameters": map[string]string{}, "side_effect": "read-only request; no state change"})
			}
			c := factory(cmd.Context())

			result, err := c.GetWebhooks()
			if err != nil {
				return failCmd(cmd, err)
			}

			if jsonOutput {
				out, _ := json.MarshalIndent(result, "", "  ")
				fmt.Println(string(out))
			} else {
				if v, ok := result["url"]; ok && v != nil && v != "" {
					fmt.Printf("Webhook URL: %q\n", fmt.Sprint(v))
					if hooks, ok := result["hooks"].(map[string]interface{}); ok {
						fmt.Println("Enabled hooks:")
						for hook, enabled := range hooks {
							fmt.Printf("  - %s: %v\n", hook, enabled)
						}
					}
				} else {
					fmt.Println("No webhook URL configured.")
				}
			}
			return nil
		},
		SilenceUsage: true,
	}

	webhookCmd := newSMSWebhookCmd(factory)
	inboxCmd := newSMSInboxCmd(defaultInboxDB)

	cmd.AddCommand(sendCmd)
	cmd.AddCommand(templatesCmd)
	cmd.AddCommand(sendersCmd)
	cmd.AddCommand(listenCmd)
	cmd.AddCommand(setWebhookCmd)
	cmd.AddCommand(getWebhookCmd)
	cmd.AddCommand(webhookCmd)
	cmd.AddCommand(inboxCmd)
	return cmd
}

func validateInboxOptions(path string, retentionDays int) error {
	if path != "" {
		if err := validateString("inbox database path", path); err != nil {
			return err
		}
		if err := inbox.ValidatePath(path); err != nil {
			return err
		}
	}
	if retentionDays < 0 || retentionDays > 36500 {
		return fmt.Errorf("--retention-days must be from 0 to 36500")
	}
	return nil
}

func listenerPreview(target, dbPath string, retentionDays int) map[string]any {
	var preview map[string]any
	if target == "" {
		preview = map[string]any{"method": "GET", "path": "/v1/pbx/webhooks/", "side_effect": "read current shared webhook settings; no mutation"}
	} else {
		preview = map[string]any{
			"requests": []map[string]any{
				{"method": "GET", "path": "/v1/pbx/webhooks/"},
				{"method": "POST", "path": "/v1/pbx/webhooks/url/", "parameters": map[string]string{"url": target}},
				{"method": "POST", "path": "/v1/pbx/webhooks/hooks/", "parameters": map[string]string{"sms": "true"}, "conditional": "only when SMS hook is disabled"},
				{"method": "GET", "path": "/v1/pbx/webhooks/", "purpose": "verify registered URL and SMS hook"},
			},
			"shared_hook_effects": map[string]string{
				"number_lookup":      "listener has no consumer; if enabled, setup stops before URL changes",
				"call_tracking":      "listener has no consumer; if enabled, setup stops before URL changes",
				"sms":                "delivered to this listener if enabled",
				"speech_recognition": "listener has no consumer; if enabled, setup stops before URL changes",
			},
			"remote_hook_state": "unknown offline; run 'sms webhook inspect' first; route enabled non-SMS hooks to their existing consumer or disable them",
			"side_effect":       "replace account-wide webhook destination and ensure SMS hook enabled only when no non-SMS hook is enabled",
		}
	}
	if dbPath != "" {
		preview["local_inbox"] = map[string]any{"database": dbPath, "retention_days": retentionDays, "privacy": "database 0600 in private 0700 parent"}
	}
	return preview
}

func runConfiguredSMSListener(ctx context.Context, port, target string, c SMSClient, jsonOutput bool, echoTimeout time.Duration, dbPath string, retentionDays int) error {
	return runConfiguredListener(ctx, port, target, c, jsonOutput, echoTimeout, dbPath, retentionDays, false)
}

func runConfiguredListener(ctx context.Context, port, target string, c SMSClient, jsonOutput bool, echoTimeout time.Duration, dbPath string, retentionDays int, acceptOther bool) error {
	var store SMSInbox
	if dbPath != "" {
		var err error
		database, err := inbox.Open(dbPath, retentionDays)
		if err != nil {
			return client.WrapError(client.ErrorRuntime, err)
		}
		defer func() { _ = database.Close() }()
		store = database
	}
	return runWebhookListener(ctx, port, target, c, jsonOutput, echoTimeout, store, acceptOther)
}
