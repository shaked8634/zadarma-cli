package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/zadarma/zadarma-cli/internal/client"
	"github.com/zadarma/zadarma-cli/internal/log"
)

// NewSIPCmd creates the 'sip' command group.
func NewSIPCmd(factory ClientFactory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sip",
		Short: "Manage SIP accounts",
		Long:  "SIP account management commands",
		// Do not show usage on API/runtime errors
		SilenceUsage: true,
	}

	cmd.AddCommand(
		newSIPForwardingCmd(factory),
		&cobra.Command{
			Use:          "list",
			Short:        "List SIP accounts",
			SilenceUsage: true,
			RunE: func(cmd *cobra.Command, args []string) error {
				jsonOutput := wantsJSON(cmd)
				if dryRun(cmd) {
					return printPreview(cmd, map[string]any{"method": "GET", "path": "/v1/sip/", "parameters": map[string]string{}, "side_effect": "read-only request; no state change"})
				}
				c := factory()

				sips, err := c.GetSIPs()
				if err != nil {
					log.Debugf("SIP account lookup failed (details redacted)")
					return failCmd(cmd, err)
				}

				if jsonOutput {
					out, _ := json.MarshalIndent(sips, "", "  ")
					fmt.Println(string(out))
				} else {
					if len(sips) == 0 {
						fmt.Println("No SIP accounts found.")
						return nil
					}
					printSIPTable(sips)
				}
				return nil
			},
		},
		&cobra.Command{
			Use:          "info <ID>",
			Short:        "Get SIP account info",
			Args:         cobra.ExactArgs(1),
			SilenceUsage: true,
			RunE: func(cmd *cobra.Command, args []string) error {
				jsonOutput := wantsJSON(cmd)
				id := args[0]
				if err := client.ValidateResourceID(id); err != nil {
					return failCmd(cmd, err)
				}
				if dryRun(cmd) {
					return printPreview(cmd, map[string]any{"method": "GET", "path": "/v1/sip/" + id + "/status/", "parameters": map[string]string{}, "side_effect": "read-only request; no state change"})
				}
				c := factory()

				isOnline, err := c.GetSIPStatus(id)
				if err != nil {
					log.Debugf("SIP status lookup failed (details redacted)")
					return failCmd(cmd, err)
				}

				if jsonOutput {
					out := map[string]any{
						"sip":       id,
						"is_online": isOnline,
						"status":    map[bool]string{true: "online", false: "offline"}[isOnline],
					}
					b, _ := json.MarshalIndent(out, "", "  ")
					fmt.Println(string(b))
				} else {
					// Print a small table with SIP ID and status to match CLI style
					printSIPStatusTable(id, isOnline)
				}
				return nil
			},
		},
	)

	callerIDCmd := &cobra.Command{
		Use:          "caller-id",
		Short:        "Set caller ID for a SIP account",
		Long:         "Set the caller ID ( CallerID ) for outgoing calls from a SIP account.",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			jsonOutput := wantsJSON(cmd)
			sipID, _ := cmd.Flags().GetString("id")
			number, _ := cmd.Flags().GetString("number")

			if sipID == "" {
				return failCmd(cmd, fmt.Errorf("--id is required"))
			}
			if number == "" {
				return failCmd(cmd, fmt.Errorf("--number is required"))
			}
			if err := validateString("SIP ID", sipID); err != nil {
				return failCmd(cmd, err)
			}
			if err := client.ValidateResourceID(sipID); err != nil {
				return failCmd(cmd, err)
			}
			if err := validateString("number", number); err != nil {
				return failCmd(cmd, err)
			}
			if dryRun(cmd) {
				return printPreview(cmd, map[string]any{"method": "PUT", "path": "/v1/sip/callerid/", "parameters": map[string]string{"id": sipID, "number": number}, "side_effect": "update caller ID"})
			}

			c := factory()

			result, err := c.SetSipCallerID(sipID, number)
			if err != nil {
				log.Debugf("Caller ID update failed (details redacted)")
				return failCmd(cmd, err)
			}

			if jsonOutput {
				out, _ := json.MarshalIndent(result, "", "  ")
				fmt.Println(string(out))
			} else {
				fmt.Printf("Caller ID set successfully for SIP %s\n", sipID)
				if n, ok := result["caller_id"].(string); ok {
					fmt.Printf("Caller ID: %s\n", n)
				}
			}
			return nil
		},
	}

	// Add flags for caller-id command
	callerIDCmd.Flags().String("id", "", "SIP account ID")
	callerIDCmd.Flags().String("number", "", "Caller ID number to set")
	cmd.AddCommand(callerIDCmd)

	return cmd
}

func newSIPForwardingCmd(factory ClientFactory) *cobra.Command {
	root := &cobra.Command{Use: "forwarding", Short: "Inspect or change SIP call forwarding", Long: "Forwarding is managed per SIP login. Status changes and destination changes are separate operations."}
	show := &cobra.Command{Use: "show [id]", Short: "Show forwarding settings", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		id := ""
		if len(args) > 0 {
			id = args[0]
			if err := client.ValidateResourceID(id); err != nil {
				return failCmd(cmd, err)
			}
		}
		if dryRun(cmd) {
			params := map[string]string{}
			if id != "" {
				params["id"] = id
			}
			return printPreview(cmd, map[string]any{"method": "GET", "path": "/v1/sip/redirection/", "parameters": params, "side_effect": "read-only lookup; dry-run reports the request"})
		}
		rows, err := factory().GetSIPRedirections(id)
		if err != nil {
			return failCmd(cmd, err)
		}
		if wantsJSON(cmd) {
			b, _ := json.MarshalIndent(rows, "", "  ")
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(b))
		} else {
			for _, r := range rows {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "SIP %v: %v, condition %v, %v %v\n", r["sip_id"], r["status"], r["condition"], r["destination"], r["destination_value"])
			}
		}
		return nil
	}}
	status := &cobra.Command{Use: "status", Short: "Change forwarding status without changing its destination", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		id, _ := cmd.Flags().GetString("id")
		value, _ := cmd.Flags().GetString("status")
		if err := client.ValidateResourceID(id); err != nil {
			return failCmd(cmd, err)
		}
		if value != "on" && value != "off" {
			return failCmd(cmd, fmt.Errorf("--status must be on or off"))
		}
		p := map[string]string{"id": id, "status": value}
		if dryRun(cmd) {
			return printPreview(cmd, map[string]any{"method": "PUT", "path": "/v1/sip/redirection/", "parameters": p, "side_effect": "changes forwarding status for this SIP login"})
		}
		res, err := factory().SetSIPForwardingStatus(id, value)
		if err != nil {
			return failCmd(cmd, err)
		}
		return writeJSONOrText(cmd, res, fmt.Sprintf("Forwarding status for SIP %s set to %s", id, value))
	}}
	status.Flags().String("id", "", "SIP ID")
	_ = status.MarkFlagRequired("id")
	status.Flags().String("status", "", "on or off")
	_ = status.MarkFlagRequired("status")
	destination := &cobra.Command{Use: "destination", Short: "Change forwarding destination without changing its status", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		id, _ := cmd.Flags().GetString("id")
		number, _ := cmd.Flags().GetString("number")
		condition, _ := cmd.Flags().GetString("condition")
		if err := client.ValidateResourceID(id); err != nil {
			return failCmd(cmd, err)
		}
		if err := client.ValidatePhoneNumber(number); err != nil {
			return failCmd(cmd, err)
		}
		if condition != "" && condition != "always" && condition != "unavailable" {
			return failCmd(cmd, fmt.Errorf("--condition must be always or unavailable"))
		}
		p := map[string]string{"id": id, "type": "phone", "number": number}
		if condition != "" {
			p["condition"] = condition
		}
		if dryRun(cmd) {
			return printPreview(cmd, map[string]any{"method": "PUT", "path": "/v1/sip/redirection/", "parameters": p, "side_effect": "changes forwarding destination for this SIP login"})
		}
		res, err := factory().SetSIPForwardingDestination(id, number, condition)
		if err != nil {
			return failCmd(cmd, err)
		}
		return writeJSONOrText(cmd, res, fmt.Sprintf("Forwarding destination for SIP %s updated", id))
	}}
	destination.Flags().String("id", "", "SIP ID")
	_ = destination.MarkFlagRequired("id")
	destination.Flags().String("number", "", "Purchased phone number")
	_ = destination.MarkFlagRequired("number")
	destination.Flags().String("condition", "", "always or unavailable (default: provider setting)")
	root.AddCommand(show, status, destination)
	return root
}

func writeJSONOrText(cmd *cobra.Command, value map[string]interface{}, message string) error {
	if wantsJSON(cmd) {
		b, _ := json.MarshalIndent(value, "", "  ")
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(b))
	} else {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), message)
	}
	return nil
}

// printSIPTable renders SIP accounts as a formatted table
func printSIPTable(sips []map[string]interface{}) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	defer func() { _ = w.Flush() }()

	// Print header
	_, _ = fmt.Fprintln(w, "ID\tDISPLAY NAME\tLINES")
	_, _ = fmt.Fprintln(w, "---\t------------\t-----")

	// Print rows
	for _, sip := range sips {
		id := getStringField(sip, "id", "-")
		displayName := getStringField(sip, "display_name", "-")
		lines := getStringField(sip, "lines", "-")

		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", id, displayName, lines)
	}
}

// printSIPStatusTable prints the status of a single SIP account in table form
func printSIPStatusTable(id string, isOnline bool) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	defer func() { _ = w.Flush() }()

	_, _ = fmt.Fprintln(w, "SIP\tSTATUS")
	_, _ = fmt.Fprintln(w, "---\t------")

	status := "offline"
	if isOnline {
		status = "online"
	}

	_, _ = fmt.Fprintf(w, "%s\t%s\n", id, status)
}
