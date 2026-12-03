package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zadarma/zadarma-cli/internal/client"
)

func TestPhoneRoutePreviewIsOfflineAndIncludesRestore(t *testing.T) {
	cmd := NewPhoneCmd(func() *client.Client { t.Fatal("factory called during dry-run"); return nil })
	result, err := testDryRunRoot(cmd, "phone", "route", "set", "14155550123", "--sip-id", "10002", "--previous-sip-id", "10001")
	if err != nil {
		t.Fatal(err)
	}
	params := result["parameters"].(map[string]any)
	if params["number"] != "14155550123" || params["sip_id"] != "10002" {
		t.Fatalf("parameters=%v", params)
	}
	restore := result["restore_preview"].(map[string]any)
	paramsRestore := restore["parameters"].(map[string]any)
	if paramsRestore["sip_id"] != "10001" || restore["compare_previous_sip_id"] != "10002" || !strings.Contains(restore["command_preview"].(string), "--sip-id '10001'") {
		t.Fatalf("restore=%v", restore)
	}
}

func TestPhoneRoutePreviewRequiresPriorRoute(t *testing.T) {
	cmd := NewPhoneCmd(func() *client.Client { t.Fatal("factory called during dry-run"); return nil })
	_, err := testDryRunRoot(cmd, "phone", "route", "set", "14155550123", "--sip-id", "10002")
	if err == nil || !strings.Contains(err.Error(), "previous-sip-id") {
		t.Fatalf("expected missing prior-route error, got %v", err)
	}
}

func TestPhoneRouteWriteFailureAfterWriteHasRestorePreview(t *testing.T) {
	for _, mode := range []string{"readback-failure", "mismatch"} {
		t.Run(mode, func(t *testing.T) {
			readbacks, writes := 0, 0
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1/direct_numbers/":
					_, _ = fmt.Fprint(w, `{"status":"success","info":[{"number":"14155550123"}]}`)
				case "/v1/direct_numbers/number/":
					readbacks++
					if mode == "readback-failure" && readbacks == 2 {
						http.Error(w, `{"status":"error"}`, http.StatusInternalServerError)
						return
					}
					if readbacks == 1 {
						_, _ = fmt.Fprint(w, `{"status":"success","info":{"number":"14155550123","sip":"10001"}}`)
					} else if mode == "mismatch" {
						_, _ = fmt.Fprint(w, `{"status":"success","info":{"number":"14155550123","sip":"10003"}}`)
					} else {
						_, _ = fmt.Fprint(w, `{"status":"success","info":{"number":"14155550123","sip":"10002"}}`)
					}
				case "/v1/sip/":
					_, _ = fmt.Fprint(w, `{"status":"success","sips":[{"id":"10002"}]}`)
				case "/v1/direct_numbers/set_sip_id/":
					if r.Method != http.MethodPut {
						t.Errorf("method=%s", r.Method)
					}
					if err := r.ParseForm(); err != nil {
						t.Error(err)
					}
					if r.PostForm.Get("number") != "14155550123" || r.PostForm.Get("sip_id") != "10002" || len(r.PostForm) != 2 {
						t.Errorf("form=%v", r.PostForm)
					}
					writes++
					_, _ = fmt.Fprint(w, `{"status":"success"}`)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer provider.Close()
			factory := func() *client.Client {
				return client.NewClientForEndpoint("synthetic-key", "synthetic-secret", false, provider.URL)
			}
			root := &cobra.Command{Use: "zadarma-cli", SilenceErrors: true, SilenceUsage: true}
			root.PersistentFlags().String("output", "json", "")
			root.PersistentFlags().Bool("dry-run", false, "")
			root.AddCommand(NewPhoneCmd(factory))
			root.SetArgs([]string{"phone", "route", "set", "14155550123", "--sip-id", "10002", "--previous-sip-id", "10001"})
			var out strings.Builder
			root.SetOut(&out)
			err := root.ExecuteContext(context.Background())
			if err == nil || !strings.Contains(err.Error(), "restore preview") {
				t.Fatalf("err=%v output=%s", err, out.String())
			}
			if writes != 1 {
				t.Fatalf("writes=%d", writes)
			}
		})
	}
}

func TestSIPForwardingDryRunContractsAreDistinct(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want map[string]string
	}{{[]string{"sip", "forwarding", "status", "--id", "10001", "--status", "off"}, map[string]string{"id": "10001", "status": "off"}}, {[]string{"sip", "forwarding", "destination", "--id", "10001", "--number", "14155550123", "--condition", "unavailable"}, map[string]string{"id": "10001", "type": "phone", "number": "14155550123", "condition": "unavailable"}}} {
		cmd := NewSIPCmd(func() *client.Client { t.Fatal("factory called during dry-run"); return nil })
		result, err := testDryRunRoot(cmd, tc.args...)
		if err != nil {
			t.Fatal(err)
		}
		params := result["parameters"].(map[string]any)
		want, _ := json.Marshal(tc.want)
		got, _ := json.Marshal(params)
		if string(got) != string(want) {
			t.Fatalf("params=%s want=%s", got, want)
		}
	}
}
