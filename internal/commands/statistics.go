package commands

import (
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	"github.com/spf13/cobra"
)

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}

func formatFloat(v interface{}) string {
	if v == nil {
		return "-"
	}
	switch val := v.(type) {
	case float64:
		return fmt.Sprintf("%.2f", val)
	case string:
		return val
	default:
		return fmt.Sprintf("%v", v)
	}
}

func getStringOrDefault(m map[string]interface{}, key, def string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
		return fmt.Sprintf("%v", v)
	}
	return def
}

// NewStatisticsCmd creates the 'statistics' command.
func NewStatisticsCmd(factory ClientFactory) *cobra.Command {
	var start, end string
	var sip int

	cmd := &cobra.Command{
		Use:          "statistics",
		Short:        "Get call statistics",
		Long:         "Get call statistics from your Zadarma account",
		SilenceUsage: true,
		PreRunE: func(cmd *cobra.Command, args []string) error {
			const timeFormat = "2006-01-02 15:04:05"
			if start != "" {
				if _, err := time.Parse(timeFormat, start); err != nil {
					return fmt.Errorf("invalid start date format: %s. Expected YYYY-MM-DD HH:MM:SS", start)
				}
			}
			if end != "" {
				if _, err := time.Parse(timeFormat, end); err != nil {
					return fmt.Errorf("invalid end date format: %s. Expected YYYY-MM-DD HH:MM:SS", end)
				}
			}
			if cmd.Flags().Changed("sip") && sip <= 0 {
				return fmt.Errorf("invalid sip: %d. Must be a positive integer", sip)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			jsonOutput, _ := cmd.Flags().GetBool("json")
			if !jsonOutput {
				if jb, _ := cmd.Root().PersistentFlags().GetBool("json"); jb {
					jsonOutput = true
				}
				of, _ := cmd.Root().PersistentFlags().GetString("output")
				jsonOutput = jsonOutput || of == "json"
			}
			params := url.Values{}
			if start != "" {
				params.Set("start", start)
			}
			if end != "" {
				params.Set("end", end)
			}
			if sip != 0 {
				params.Set("sip", fmt.Sprintf("%d", sip))
			}
			previewParams := map[string]string{}
			for k, values := range params {
				if len(values) > 0 {
					previewParams[k] = values[0]
				}
			}
			if dryRun(cmd) {
				return printPreview(cmd, map[string]any{"method": "GET", "path": "/v1/statistics/", "parameters": previewParams, "side_effect": "read-only request; no state change"})
			}
			c := factory()

			stats, err := c.GetStatistics(params)
			if err != nil {
				return failCmd(cmd, err)
			}

			if jsonOutput {
				out, _ := json.MarshalIndent(stats, "", "  ")
				fmt.Println(string(out))
			} else {
				if len(stats) == 0 {
					fmt.Println("No statistics found for the given period.")
					return nil
				}

				// Print header
				fmt.Printf("%-19s | %-6s | %-10s | %-10s | %-8s | %-8s | %-10s | %s\n",
					"Time", "SIP", "From", "To", "Duration", "Cost", "Currency", "Description")
				fmt.Println("-------------------------------------------------------------------------------------------------------------------------------------------------------")
				for _, s := range stats {
					from := getStringOrDefault(s, "from", "-")
					to := getStringOrDefault(s, "to", "-")
					sip := getStringOrDefault(s, "sip", "-")
					duration := formatFloat(s["billseconds"])
					cost := formatFloat(s["cost"])
					billcost := formatFloat(s["billcost"])
					currency := getStringOrDefault(s, "currency", "-")
					desc := getStringOrDefault(s, "description", "-")
					disp := getStringOrDefault(s, "disposition", "-")
					hangup := getStringOrDefault(s, "hangupcause", "-")

					fmt.Printf("%-19s | %-6s | %-10s | %-10s | %-8s | %-8s | %-10s | %s\n",
						getStringOrDefault(s, "callstart", "-"),
						truncate(sip, 6),
						truncate(from, 10),
						truncate(to, 10),
						duration,
						cost+" ("+billcost+")",
						currency,
						desc+" ["+disp+","+hangup+"]",
					)
				}
			}

			return nil
		},
	}

	cmd.Flags().StringVar(&start, "start", "", "Start date (YYYY-MM-DD HH:MM:SS)")
	cmd.Flags().StringVar(&end, "end", "", "End date (YYYY-MM-DD HH:MM:SS)")
	cmd.Flags().IntVar(&sip, "sip", 0, "SIP account to filter by (integer)")

	return cmd
}
