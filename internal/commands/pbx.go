package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

// NewPBXCmd creates the 'pbx' command group.
func NewPBXCmd(factory ClientFactory) *cobra.Command {
	cmd := &cobra.Command{
		Use:          "pbx",
		Short:        "Manage PBX configuration",
		Long:         "PBX configuration and management commands",
		SilenceUsage: true,
	}

	infoCmd := &cobra.Command{
		Use:          "info",
		Short:        "Get PBX information",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			jsonOutput := wantsJSON(cmd)
			pbxID, _ := cmd.Flags().GetString("pbx-id")
			numbers, _ := cmd.Flags().GetString("numbers")
			if err := validateString("PBX ID", pbxID); err != nil {
				return failCmd(cmd, err)
			}
			if strings.ContainsAny(pbxID, "?#") {
				return failCmd(cmd, fmt.Errorf("PBX ID must not contain ? or #"))
			}
			if err := validateString("numbers", numbers); err != nil {
				return failCmd(cmd, err)
			}
			params := map[string]string{}
			if pbxID != "" {
				params["pbx_id"] = pbxID
			}
			if numbers != "" {
				params["numbers"] = numbers
			}
			if dryRun(cmd) {
				return printPreview(cmd, map[string]any{"method": "GET", "path": "/v1/pbx/internal/", "parameters": params, "side_effect": "read-only request; no state change"})
			}
			c := factory()

			pbxInfo, err := c.GetPBXInfo(pbxID, numbers)
			if err != nil {
				return failCmd(cmd, err)
			}

			if jsonOutput {
				out, _ := json.MarshalIndent(pbxInfo, "", "  ")
				fmt.Println(string(out))
				return nil
			}

			// Text output: print a simple table with pbx_id and numbers
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			defer func() { _ = w.Flush() }()

			_, _ = fmt.Fprintln(w, "pbx_id\tnumbers")
			_, _ = fmt.Fprintln(w, "------\t-------")

			pbxIDVal := ""
			if v, ok := pbxInfo["pbx_id"]; ok {
				pbxIDVal = fmt.Sprintf("%v", v)
			}

			numbersVal := ""
			if v, ok := pbxInfo["numbers"]; ok {
				switch t := v.(type) {
				case []interface{}:
					parts := make([]string, 0, len(t))
					for _, it := range t {
						parts = append(parts, fmt.Sprintf("%v", it))
					}
					numbersVal = strings.Join(parts, ",")
				default:
					numbersVal = fmt.Sprintf("%v", v)
				}
			}

			_, _ = fmt.Fprintf(w, "%s\t%s\n", pbxIDVal, numbersVal)
			return nil
		},
	}
	infoCmd.Flags().String("pbx-id", "", "PBX identifier to query")
	infoCmd.Flags().String("numbers", "", "Comma-separated list of numbers to filter")

	cmd.AddCommand(infoCmd)

	return cmd
}
