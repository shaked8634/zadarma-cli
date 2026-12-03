package commands

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zadarma/zadarma-cli/internal/client"
)

func newSMSWebhookCmd(factory SMSClientFactory) *cobra.Command {
	cmd := &cobra.Command{Use: "webhook", Aliases: []string{"webhooks"}, Short: "Inspect and manage the shared webhook", Long: "Manage the account-wide PBX webhook URL and event hooks. URL changes affect every enabled hook; inspect settings first and keep consumers for every enabled event.", Example: "zadarma-cli --output json sms webhook inspect\n  zadarma-cli --output json --dry-run sms webhook set-url https://example.net/zadarma\n  zadarma-cli --output json --dry-run sms webhook set-hook speech_recognition disable\n  zadarma-cli --output json --dry-run sms webhook clear"}

	inspect := &cobra.Command{Use: "inspect", Short: "Read the shared URL and enabled hooks", Example: "zadarma-cli --output json sms webhook inspect", RunE: func(cmd *cobra.Command, args []string) error {
		if dryRun(cmd) {
			return printPreview(cmd, map[string]any{"method": "GET", "path": "/v1/pbx/webhooks/", "side_effect": "read current shared webhook settings; no mutation"})
		}
		settings, err := factory(cmd.Context()).GetWebhooks()
		if err != nil {
			return failCmd(cmd, err)
		}
		if wantsJSON(cmd) {
			return writeWebhookJSON(cmd, settings)
		}
		urlValue, _ := settings["url"].(string)
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Shared webhook URL: %q\n", urlValue)
		for _, event := range webhookEventNames {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%-20s %t\n", event, webhookEnabled(settings, event))
		}
		return nil
	}}

	setURL := &cobra.Command{Use: "set-url <HTTPS_URL>", Args: cobra.ExactArgs(1), Short: "Replace the shared webhook URL", Long: "Replace the account-wide webhook URL. Every enabled event hook moves to the new URL; preserve a consumer for each enabled event. Save the current URL with 'sms webhook inspect' before changing it so it can be restored.", Example: "zadarma-cli --output json --dry-run sms webhook set-url https://example.net/zadarma", RunE: func(cmd *cobra.Command, args []string) error {
		target := args[0]
		if err := validateString("webhook URL", target); err != nil {
			return failCmd(cmd, err)
		}
		if err := client.ValidateWebhookURL(target); err != nil {
			return failCmd(cmd, err)
		}
		if dryRun(cmd) {
			return printPreview(cmd, map[string]any{"method": "POST", "path": "/v1/pbx/webhooks/url/", "parameters": map[string]string{"url": target}, "affected_hook_types": webhookEventNames, "remote_hook_state": "unknown offline; run 'sms webhook inspect' first", "side_effect": "replace the shared destination for every currently enabled hook; hook enablement remains unchanged"})
		}
		c := factory(cmd.Context())
		before, err := c.GetWebhooks()
		if err != nil {
			return failCmd(cmd, err)
		}
		if current, _ := before["url"].(string); current == target {
			return writeWebhookResult(cmd, map[string]any{"changed": false, "settings": before})
		}
		if _, err := c.SetWebhook(target); err != nil {
			return failCmd(cmd, err)
		}
		after, err := c.GetWebhooks()
		if err != nil {
			return failCmd(cmd, fmt.Errorf("partial account update: URL was changed but verification failed; restore the previous URL %q: %w", before["url"], err))
		}
		if got, _ := after["url"].(string); got != target {
			return failCmd(cmd, client.ProviderErrorf("partial account update: provider did not retain the new URL; restore the previous URL %q", before["url"]))
		}
		return writeWebhookResult(cmd, map[string]any{"changed": true, "previous": before, "current": after})
	}}

	setHook := &cobra.Command{Use: "set-hook <EVENT> <enable|disable>", Args: cobra.ExactArgs(2), Short: "Enable or disable one event hook", Long: "Change one event flag without changing the other hooks. Supported events: number_lookup, call_tracking, sms, speech_recognition.", Example: "zadarma-cli --output json --dry-run sms webhook set-hook speech_recognition disable", RunE: func(cmd *cobra.Command, args []string) error {
		event, state := args[0], args[1]
		valid := false
		for _, name := range webhookEventNames {
			if event == name {
				valid = true
				break
			}
		}
		if !valid {
			return failCmd(cmd, fmt.Errorf("event must be one of %s", strings.Join(webhookEventNames, ", ")))
		}
		if state != "enable" && state != "disable" {
			return failCmd(cmd, fmt.Errorf("state must be enable or disable"))
		}
		enabled := state == "enable"
		if dryRun(cmd) {
			return printPreview(cmd, map[string]any{"method": "POST", "path": "/v1/pbx/webhooks/hooks/", "parameters": map[string]string{event: fmt.Sprint(enabled)}, "side_effect": "change this event only; all other hook flags are preserved", "remote_url_state": "unknown offline; enabling requires an existing shared URL"})
		}
		c := factory(cmd.Context())
		before, err := c.GetWebhooks()
		if err != nil {
			return failCmd(cmd, err)
		}
		if enabled {
			if urlValue, _ := before["url"].(string); urlValue == "" {
				return failCmd(cmd, client.ProviderErrorf("cannot enable webhook event without a configured shared URL"))
			}
		}
		if webhookEnabled(before, event) == enabled {
			return writeWebhookResult(cmd, map[string]any{"changed": false, "event": event, "enabled": enabled, "settings": before})
		}
		if _, err := c.SetWebhookHook(event, enabled); err != nil {
			return failCmd(cmd, err)
		}
		after, err := c.GetWebhooks()
		if err != nil {
			return failCmd(cmd, fmt.Errorf("partial account update: %s hook may have changed but verification failed: %w", event, err))
		}
		if webhookEnabled(after, event) != enabled {
			return failCmd(cmd, client.ProviderErrorf("partial account update: provider did not retain %s=%t", event, enabled))
		}
		return writeWebhookResult(cmd, map[string]any{"changed": true, "event": event, "enabled": enabled, "previous": before, "current": after})
	}}

	clear := &cobra.Command{Use: "clear", Short: "Delete the shared webhook URL", Long: "Delete the shared webhook URL. Enabled hook flags remain enabled but cannot deliver events until a URL is restored. Record the URL first with 'sms webhook inspect'.", Example: "zadarma-cli --output json --dry-run sms webhook clear", RunE: func(cmd *cobra.Command, args []string) error {
		if dryRun(cmd) {
			return printPreview(cmd, map[string]any{"method": "DELETE", "path": "/v1/pbx/webhooks/url/", "affected_hook_types": webhookEventNames, "side_effect": "remove the shared destination; enabled hook flags remain configured but no longer have a callback URL", "restore": "run 'sms webhook set-url <saved-url>'"})
		}
		c := factory(cmd.Context())
		before, err := c.GetWebhooks()
		if err != nil {
			return failCmd(cmd, err)
		}
		if current, _ := before["url"].(string); current == "" {
			return writeWebhookResult(cmd, map[string]any{"changed": false, "settings": before})
		}
		if _, err := c.DeleteWebhook(); err != nil {
			return failCmd(cmd, err)
		}
		after, err := c.GetWebhooks()
		if err != nil {
			return failCmd(cmd, fmt.Errorf("partial account update: shared URL may have been deleted but verification failed; restore %q: %w", before["url"], err))
		}
		if current, _ := after["url"].(string); current != "" {
			return failCmd(cmd, client.ProviderErrorf("partial account update: shared URL was not cleared; restore or inspect the current settings"))
		}
		return writeWebhookResult(cmd, map[string]any{"changed": true, "previous": before, "current": after})
	}}
	cmd.AddCommand(inspect, setURL, setHook, clear)
	return cmd
}

func writeWebhookJSON(cmd *cobra.Command, value any) error {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), string(encoded))
	return err
}

func writeWebhookResult(cmd *cobra.Command, value map[string]any) error {
	if wantsJSON(cmd) {
		return writeWebhookJSON(cmd, value)
	}
	if changed, ok := value["changed"].(bool); ok && !changed {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Webhook settings already match the requested state.")
	}
	if event, ok := value["event"].(string); ok {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Webhook event %s is now %t.\n", event, value["enabled"])
	} else if changed, ok := value["changed"].(bool); ok && changed {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Webhook settings updated.")
	}
	if previous, ok := value["previous"].(map[string]interface{}); ok {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Previous URL: %q\n", previous["url"])
	}
	if current, ok := value["current"].(map[string]interface{}); ok {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Current URL: %q\n", current["url"])
	}
	if settings, ok := value["settings"].(map[string]interface{}); ok {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Shared webhook URL: %q\n", settings["url"])
	}
	return nil
}
