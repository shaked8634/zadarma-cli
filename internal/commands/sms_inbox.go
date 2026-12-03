package commands

import (
	"fmt"
	"os"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/zadarma/zadarma-cli/internal/client"
	"github.com/zadarma/zadarma-cli/internal/inbox"
)

func newSMSInboxCmd(defaultDB string) *cobra.Command {
	cmd := &cobra.Command{Use: "inbox", Short: "Read locally stored incoming SMS", Long: "Read authenticated SMS deliveries from the optional private SQLite inbox. Listening remains stdout-only unless --inbox-db or ZADARMA_SMS_INBOX_DB enables storage.", Example: "zadarma-cli --output json sms inbox list --db ~/.local/state/zadarma-cli/inbox.db --after-id 0 --limit 25\n  zadarma-cli --output json sms inbox show 1 --db ~/.local/state/zadarma-cli/inbox.db"}
	var dbPath string
	open := func() (*inbox.Store, error) {
		if err := validateString("inbox database path", dbPath); err != nil {
			return nil, err
		}
		if err := inbox.ValidatePath(dbPath); err != nil {
			return nil, err
		}
		return inbox.OpenReadOnly(dbPath)
	}
	list := &cobra.Command{Use: "list", Short: "List stored messages with keyset pagination", Example: "zadarma-cli --output json sms inbox list --db ~/.local/state/zadarma-cli/inbox.db --after-id 0 --limit 25", RunE: func(cmd *cobra.Command, args []string) error {
		after, _ := cmd.Flags().GetInt64("after-id")
		limit, _ := cmd.Flags().GetInt("limit")
		if dbPath == "" {
			return failCmd(cmd, fmt.Errorf("--db or ZADARMA_SMS_INBOX_DB is required"))
		}
		if after < 0 {
			return failCmd(cmd, fmt.Errorf("--after-id must be 0 or greater"))
		}
		if limit < 1 || limit > inbox.MaxPageSize {
			return failCmd(cmd, fmt.Errorf("--limit must be from 1 to %d", inbox.MaxPageSize))
		}
		if err := inbox.ValidatePath(dbPath); err != nil {
			return failCmd(cmd, err)
		}
		if dryRun(cmd) {
			return printPreview(cmd, map[string]any{"storage": "sqlite", "database": dbPath, "query": "list", "after_id": after, "limit": limit, "side_effect": "read-only local operation"})
		}
		if _, err := os.Stat(dbPath); err != nil {
			return failCmd(cmd, client.WrapError(client.ErrorRuntime, fmt.Errorf("inbox database does not exist or is unavailable: %w", err)))
		}
		store, err := open()
		if err != nil {
			return failCmd(cmd, client.WrapError(client.ErrorRuntime, err))
		}
		defer func() { _ = store.Close() }()
		page, err := store.List(cmd.Context(), after, limit)
		if err != nil {
			return failCmd(cmd, client.WrapError(client.ErrorRuntime, err))
		}
		if wantsJSON(cmd) {
			return writeWebhookJSON(cmd, page)
		}
		for _, m := range page.Messages {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "id=%d received=%s from=%q to=%q text=%q\n", m.ID, m.ReceivedAt.Format("2006-01-02T15:04:05Z07:00"), m.CallerID, m.CallerDID, m.Text)
		}
		if page.NextAfterID > 0 {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "next: --after-id %d\n", page.NextAfterID)
		}
		return nil
	}}
	list.Flags().StringVar(&dbPath, "db", defaultDB, "Private SQLite inbox path (or ZADARMA_SMS_INBOX_DB)")
	list.Flags().Int64("after-id", 0, "Return messages with a greater local ID")
	list.Flags().Int("limit", 25, "Maximum messages to return (1-100)")
	show := &cobra.Command{Use: "show <ID>", Args: cobra.ExactArgs(1), Short: "Show one stored message by stable local ID", Example: "zadarma-cli --output json sms inbox show 1 --db ~/.local/state/zadarma-cli/inbox.db", RunE: func(cmd *cobra.Command, args []string) error {
		if dbPath == "" {
			return failCmd(cmd, fmt.Errorf("--db or ZADARMA_SMS_INBOX_DB is required"))
		}
		id, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil || id < 1 {
			return failCmd(cmd, fmt.Errorf("ID must be a positive local inbox ID"))
		}
		if err := inbox.ValidatePath(dbPath); err != nil {
			return failCmd(cmd, err)
		}
		if dryRun(cmd) {
			return printPreview(cmd, map[string]any{"storage": "sqlite", "database": dbPath, "query": "show", "id": id, "side_effect": "read-only local operation"})
		}
		if _, err := os.Stat(dbPath); err != nil {
			return failCmd(cmd, client.WrapError(client.ErrorRuntime, fmt.Errorf("inbox database does not exist or is unavailable: %w", err)))
		}
		store, err := open()
		if err != nil {
			return failCmd(cmd, client.WrapError(client.ErrorRuntime, err))
		}
		defer func() { _ = store.Close() }()
		message, err := store.Show(cmd.Context(), id)
		if err != nil {
			return failCmd(cmd, client.WrapError(client.ErrorRuntime, err))
		}
		if wantsJSON(cmd) {
			return writeWebhookJSON(cmd, message)
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "ID: %d\nReceived: %s\nFrom: %q\nTo: %q\nText: %q\n", message.ID, message.ReceivedAt.Format("2006-01-02T15:04:05Z07:00"), message.CallerID, message.CallerDID, message.Text)
		return nil
	}}
	show.Flags().StringVar(&dbPath, "db", defaultDB, "Private SQLite inbox path (or ZADARMA_SMS_INBOX_DB)")
	cmd.AddCommand(list, show)
	return cmd
}
