package commands

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zadarma/zadarma-cli/internal/client"
	"github.com/zadarma/zadarma-cli/internal/log"
)

func TestCommandDebugFailureLogsRedactCredentialsInputsAndPayload(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, "response-secret-marker")
	}))
	defer provider.Close()
	api := client.NewClientForEndpoint("api-key-marker", "api-secret-marker", true, provider.URL)
	defer log.SetDebug(false)
	old := os.Stderr
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = write
	root := &cobra.Command{Use: "zadarma-cli", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().String("output", "json", "")
	root.AddCommand(NewPhoneCmd(func() *client.Client { return api }))
	root.SetArgs([]string{"phone", "number", "15551234567"})
	execErr := root.Execute()
	_ = write.Close()
	os.Stderr = old
	if execErr == nil {
		t.Fatal("expected provider failure")
	}
	logs, err := io.ReadAll(read)
	_ = read.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"api-key-marker", "api-secret-marker", "15551234567", "response-secret-marker"} {
		if strings.Contains(string(logs), marker) {
			t.Fatalf("debug output leaked %q: %s", marker, logs)
		}
	}
}
