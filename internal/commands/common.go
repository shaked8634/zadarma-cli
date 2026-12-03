package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zadarma/zadarma-cli/internal/client"
)

var encodedPattern = regexp.MustCompile(`%[0-9a-fA-F]{2}`)

func validateString(name, value string) error {
	if strings.IndexFunc(value, func(r rune) bool { return r < 0x20 }) >= 0 {
		return fmt.Errorf("%s contains a control character", name)
	}
	if encodedPattern.MatchString(value) {
		return fmt.Errorf("%s must not contain percent-encoded sequences", name)
	}
	return nil
}

func validatePort(value string) error {
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("port must be an integer from 1 to 65535")
	}
	return nil
}

// wantsJSON reports whether the current command invocation requested JSON output
// via --output=json flag.
func wantsJSON(cmd *cobra.Command) bool {
	if cmd == nil {
		return false
	}
	if root := cmd.Root(); root != nil {
		if of, err := root.PersistentFlags().GetString("output"); err == nil && of == "json" {
			return true
		}
	}
	return false
}

func dryRun(cmd *cobra.Command) bool {
	if cmd == nil || cmd.Root() == nil {
		return false
	}
	v, _ := cmd.Root().PersistentFlags().GetBool("dry-run")
	return v
}

func printPreview(cmd *cobra.Command, payload map[string]any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), string(b))
	return err
}

// failCmd preserves typed source errors and classifies local validation failures as usage.
func failCmd(_ *cobra.Command, err error) error {
	if err == nil {
		return nil
	}
	var source *client.SourceError
	if errors.As(err, &source) {
		return err
	}
	var networkError net.Error
	if errors.As(err, &networkError) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return client.WrapError(client.ErrorRuntime, err)
	}
	return client.WrapError(client.ErrorUsage, err)
}

// getStringField safely extracts string fields from response maps
func getStringField(m map[string]interface{}, key, defaultVal string) string {
	if val, ok := m[key]; ok {
		if s, ok := val.(string); ok {
			return s
		}
		return fmt.Sprintf("%v", val)
	}
	return defaultVal
}
