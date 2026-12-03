package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/zadarma/zadarma-cli/internal/client"
	"github.com/zadarma/zadarma-cli/internal/log"
)

// NewPhoneCmd creates the 'phone' command group for managing phone numbers and virtual numbers.
func NewPhoneCmd(factory ClientFactory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "phone",
		Short: "Manage phone numbers (DIDs and virtual numbers)",
		Long:  "Commands for managing owned phone numbers and exploring virtual number availability.",
		// Do not show usage on API/runtime errors
		SilenceUsage: true,
	}

	cmd.AddCommand(
		newPhoneRouteCmd(factory),
		newPhoneListCmd(factory),
		newPhoneCountriesParentCmd(factory),
		newPhoneCountryParentCmd(factory),
		newPhoneNumberCmd(factory),
	)

	return cmd
}

func newPhoneRouteCmd(factory ClientFactory) *cobra.Command {
	root := &cobra.Command{Use: "route", Short: "Inspect or route an owned direct number", Long: "Route calls from an owned DID to an existing SIP login. Writes are not retried automatically."}
	show := &cobra.Command{Use: "show <number>", Short: "Show the current live SIP destination", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if err := client.ValidatePhoneNumber(args[0]); err != nil {
			return failCmd(cmd, err)
		}
		if dryRun(cmd) {
			return printPreview(cmd, map[string]any{"method": "GET", "path": "/v1/direct_numbers/number/", "parameters": map[string]string{"number": args[0]}, "side_effect": "read-only live lookup; dry-run reports the requested lookup"})
		}
		info, err := factory().GetDirectNumber(args[0])
		if err != nil {
			return failCmd(cmd, err)
		}
		if wantsJSON(cmd) {
			b, _ := json.MarshalIndent(map[string]any{"number": info["number"], "sip_id": info["sip"], "sip_name": info["sip_name"], "status": info["status"]}, "", "  ")
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(b))
		} else {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Number: %v\nSIP destination: %v (%v)\nStatus: %v\n", info["number"], info["sip"], info["sip_name"], info["status"])
		}
		return nil
	}}
	set := &cobra.Command{Use: "set <number>", Short: "Route an owned DID to an existing SIP login", Long: "Set routing after reviewing the current route. --previous-sip-id is required and acts as a compare-before-write guard; keep it for restoration.", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		sipID, _ := cmd.Flags().GetString("sip-id")
		previous, _ := cmd.Flags().GetString("previous-sip-id")
		if err := client.ValidatePhoneNumber(args[0]); err != nil {
			return failCmd(cmd, err)
		}
		if err := client.ValidateResourceID(sipID); err != nil {
			return failCmd(cmd, fmt.Errorf("invalid --sip-id: %w", err))
		}
		if err := client.ValidateResourceID(previous); err != nil {
			return failCmd(cmd, fmt.Errorf("invalid --previous-sip-id: %w", err))
		}
		restoreCommand := "zadarma-cli --output json --dry-run phone route set " + shellQuote(args[0]) + " --sip-id " + shellQuote(previous) + " --previous-sip-id " + shellQuote(sipID)
		restore := map[string]any{"method": "PUT", "path": "/v1/direct_numbers/set_sip_id/", "parameters": map[string]string{"number": args[0], "sip_id": previous}, "compare_previous_sip_id": sipID, "command_preview": restoreCommand}
		if dryRun(cmd) {
			return printPreview(cmd, map[string]any{"method": "PUT", "path": "/v1/direct_numbers/set_sip_id/", "parameters": map[string]string{"number": args[0], "sip_id": sipID}, "restore_preview": restore, "side_effect": "would change routing; no network calls"})
		}
		c := factory()
		owned, err := c.GetDirectNumbers(args[0])
		if err != nil {
			return failCmd(cmd, err)
		}
		if len(owned) != 1 {
			return failCmd(cmd, fmt.Errorf("number is not confirmed as owned by this account"))
		}
		prior, err := c.GetDirectNumber(args[0])
		if err != nil {
			return failCmd(cmd, err)
		}
		current := fmt.Sprint(prior["sip"])
		if current != previous {
			return failCmd(cmd, fmt.Errorf("current route changed; expected prior SIP ID %q, found %q; re-inspect before writing", previous, current))
		}
		sips, err := c.GetSIPs()
		if err != nil {
			return failCmd(cmd, err)
		}
		if !containsSIP(sips, sipID) {
			return failCmd(cmd, fmt.Errorf("--sip-id must match an existing SIP ID from sip list"))
		}
		if _, err = c.SetDirectNumberSIP(args[0], sipID); err != nil {
			return failCmd(cmd, err)
		}
		readback, err := c.GetDirectNumber(args[0])
		if err != nil {
			return failCmd(cmd, fmt.Errorf("route write may have succeeded but read-back failed; restore preview: %v: %w", restore, err))
		}
		if fmt.Sprint(readback["sip"]) != sipID {
			return failCmd(cmd, client.WrapError(client.ErrorProvider, fmt.Errorf("route write completed but read-back did not match; expected %q, received %q; restore preview: %v", sipID, readback["sip"], restore)))
		}
		result := map[string]any{"number": args[0], "sip_id": sipID, "previous_sip_id": previous, "restore_preview": restore}
		if wantsJSON(cmd) {
			b, _ := json.MarshalIndent(result, "", "  ")
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(b))
		} else {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Route set for %s to SIP %s. Restore preview: %s\n", args[0], sipID, restoreCommand)
		}
		return nil
	}}
	set.Flags().String("sip-id", "", "Existing SIP account ID shown by sip list")
	_ = set.MarkFlagRequired("sip-id")
	set.Flags().String("previous-sip-id", "", "Previously inspected SIP ID; compare-before-write and restore value")
	_ = set.MarkFlagRequired("previous-sip-id")
	root.AddCommand(show, set)
	return root
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

func containsSIP(sips []map[string]interface{}, id string) bool {
	for _, sip := range sips {
		if fmt.Sprint(sip["id"]) == id {
			return true
		}
	}
	return false
}

// newPhoneListCmd returns the 'phone list' command
func newPhoneListCmd(factory ClientFactory) *cobra.Command {
	return &cobra.Command{
		Use:   "list [number...]",
		Short: "List phone numbers",
		Long: `List phone numbers (DIDs) owned by your account.

If no numbers are specified, lists all phone numbers.
If one or more numbers are specified, retrieves information for those specific numbers.`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			jsonOutput := wantsJSON(cmd)
			if dryRun(cmd) {
				preview := map[string]any{"method": "GET", "path": "/v1/direct_numbers/", "parameters": map[string]string{}, "side_effect": "read-only request; number filtering occurs locally"}
				if len(args) > 0 {
					preview["local_filter"] = map[string]string{"numbers": strings.Join(args, ",")}
				}
				return printPreview(cmd, preview)
			}
			c := factory()

			dids, err := c.GetDirectNumbers(args...)
			if err != nil {
				log.Debugf("Phone number lookup failed (details redacted)")
				return failCmd(cmd, err)
			}

			if jsonOutput {
				out, _ := json.MarshalIndent(dids, "", "  ")
				fmt.Println(string(out))
			} else {
				if len(dids) == 0 {
					fmt.Println("No phone numbers found.")
					return nil
				}
				printPhoneTable(dids)
			}
			return nil
		},
	}
}

// newPhoneCountriesParentCmd returns the 'phone countries' command
func newPhoneCountriesParentCmd(factory ClientFactory) *cobra.Command {
	return &cobra.Command{
		Use:   "countries",
		Short: "List country codes and ISO for direct numbers",
		RunE: func(cmd *cobra.Command, args []string) error {
			jsonOutput := wantsJSON(cmd)
			if dryRun(cmd) {
				return printPreview(cmd, map[string]any{"method": "GET", "path": "/v1/direct_numbers/countries/", "parameters": map[string]string{}, "side_effect": "read-only request; no state change"})
			}
			c := factory()

			countries, err := c.GetDirectCountries()
			if err != nil {
				log.Debugf("Country lookup failed (details redacted)")
				return failCmd(cmd, err)
			}

			if jsonOutput {
				out, _ := json.MarshalIndent(countries, "", "  ")
				fmt.Println(string(out))
			} else {
				if len(countries) == 0 {
					fmt.Println("No countries found.")
					return nil
				}
				printCountriesTable(countries)
			}
			return nil
		},
	}
}

// newPhoneCountryParentCmd returns the 'phone country' command
func newPhoneCountryParentCmd(factory ClientFactory) *cobra.Command {
	return &cobra.Command{
		Use:   "country <code>",
		Short: "Get number types per country (requires ISO country code)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			jsonOutput := wantsJSON(cmd)
			if err := client.ValidateResourceID(args[0]); err != nil {
				return failCmd(cmd, err)
			}
			if dryRun(cmd) {
				return printPreview(cmd, map[string]any{"method": "GET", "path": "/v1/direct_numbers/country/", "parameters": map[string]string{"country": args[0]}, "side_effect": "read-only request; no state change"})
			}
			c := factory()

			countryData, err := c.GetDirectCountry(args[0])
			if err != nil {
				log.Debugf("Country data lookup failed (details redacted)")
				return failCmd(cmd, err)
			}

			if jsonOutput {
				out, _ := json.MarshalIndent(countryData, "", "  ")
				fmt.Println(string(out))
			} else {
				if len(countryData) == 0 {
					fmt.Printf("No direct numbers found for %s\n", args[0])
					return nil
				}
				printCountryDestinationsTable(countryData)
			}
			return nil
		},
	}
}

// newPhoneNumberCmd returns the 'phone number' command
func newPhoneNumberCmd(factory ClientFactory) *cobra.Command {
	return &cobra.Command{
		Use:   "number <number>",
		Short: "Get information about a virtual number",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			jsonOutput := wantsJSON(cmd)
			if err := client.ValidatePhoneNumber(args[0]); err != nil {
				return failCmd(cmd, err)
			}
			if dryRun(cmd) {
				return printPreview(cmd, map[string]any{"method": "GET", "path": "/v1/direct_numbers/number/", "parameters": map[string]string{"number": args[0]}, "side_effect": "read-only request; no state change"})
			}
			c := factory()

			info, err := c.GetDirectNumber(args[0])
			if err != nil {
				log.Debugf("Phone number detail lookup failed (details redacted)")
				return failCmd(cmd, err)
			}

			if jsonOutput {
				out, _ := json.MarshalIndent(info, "", "  ")
				fmt.Println(string(out))
			} else {
				printNumberInfo(info)
			}
			return nil
		},
	}
}

// printPhoneTable renders owned phone numbers as a formatted table
func printPhoneTable(phones []map[string]interface{}) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	defer func() { _ = w.Flush() }()

	// Print header
	_, _ = fmt.Fprintln(w, "NUMBER\tCOUNTRY\tSTATUS\tDESCRIPTION\tEXPIRES")
	_, _ = fmt.Fprintln(w, "------\t-------\t------\t-----------\t-------")

	// Print rows
	for _, phone := range phones {
		number := getStringField(phone, "number", "-")
		country := getStringField(phone, "country", "-")
		status := getStringField(phone, "status", "-")
		description := getStringField(phone, "description", "-")
		stopDate := getStringField(phone, "stop_date", "-")

		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", number, country, status, description, stopDate)
	}
}

// printCountriesTable renders countries as a formatted table
func printCountriesTable(countries []map[string]interface{}) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	defer func() { _ = w.Flush() }()

	// Print header
	_, _ = fmt.Fprintln(w, "COUNTRY CODE\tCOUNTRY CODE ISO\tNAME")
	_, _ = fmt.Fprintln(w, "---\t---\t----")

	// Print rows
	for _, country := range countries {
		countryCode := getStringField(country, "countryCode", "-")
		countryCodeISO := getStringField(country, "countryCodeIso", "-")
		name := getStringField(country, "name", "-")

		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", countryCode, countryCodeISO, name)
	}
}

// printCountryDestinationsTable renders destinations for a specific country
func printCountryDestinationsTable(destinations []map[string]interface{}) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	defer func() { _ = w.Flush() }()

	_, _ = fmt.Fprintln(w, "ID\tAREA_CODE\tNAME\tMONTHLY_FEE\tRECEIVE_SMS\tIS_TOLL")
	_, _ = fmt.Fprintln(w, "--\t---------\t----\t-----------\t-----------\t-------")

	for _, d := range destinations {
		id := getStringField(d, "id", "-")
		area := getStringField(d, "areaCode", "-")
		name := getStringField(d, "name", "-")
		monthly := getStringField(d, "monthly_fee", "-")
		receiveSMS := getStringField(d, "receive_sms", "-")
		isToll := getStringField(d, "is_toll", "-")

		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", id, area, name, monthly, receiveSMS, isToll)
	}
}

// printNumberInfo prints a single direct number's info as a horizontal table
func printNumberInfo(info map[string]interface{}) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	defer func() { _ = w.Flush() }()

	// Deterministic order matching user expectations
	keys := []string{
		"country",
		"currency",
		"channels",
		"autorenew_period",
		"receive_sms",
		"is_on_test",
		"direction_id",
		"number_name",
		"start_date",
		"sip_name",
		"description",
		"stop_date",
		"number",
		"status",
		"monthly_fee",
		"autorenew",
		"group_id",
		"sip",
	}

	// Build header row
	for i, k := range keys {
		if i > 0 {
			_, _ = fmt.Fprint(w, "\t")
		}
		_, _ = fmt.Fprint(w, k)
	}
	_, _ = fmt.Fprint(w, "\n")

	// Build separator row (dashes per header length)
	for i, k := range keys {
		if i > 0 {
			_, _ = fmt.Fprint(w, "\t")
		}
		dashes := strings.Repeat("-", len(k))
		_, _ = fmt.Fprint(w, dashes)
	}
	_, _ = fmt.Fprint(w, "\n")

	// Build value row
	for i, k := range keys {
		if i > 0 {
			_, _ = fmt.Fprint(w, "\t")
		}
		v := getStringField(info, k, "<nil>")
		_, _ = fmt.Fprint(w, v)
	}
	_, _ = fmt.Fprint(w, "\n")
}
