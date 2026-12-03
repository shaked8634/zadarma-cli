package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zadarma/zadarma-cli/internal/client"
)

func testDryRunRoot(cmd *cobra.Command, args ...string) (map[string]any, error) {
	root := &cobra.Command{Use: "zadarma-cli", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().String("output", "json", "")
	root.PersistentFlags().Bool("dry-run", true, "")
	root.AddCommand(cmd)
	root.SetArgs(args)
	var out bytes.Buffer
	root.SetOut(&out)
	err := root.ExecuteContext(context.Background())
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		return nil, err
	}
	return result, nil
}

func TestSMSendersPreflightUsesValidatedConstructedDestination(t *testing.T) {
	var factoryCalls int
	cmd := NewSMSCmd(func(context.Context) SMSClient { factoryCalls++; return nil })
	result, err := testDryRunRoot(cmd, "sms", "senders", "+15551230001,+18005550100")
	if err != nil {
		t.Fatal(err)
	}
	params := result["parameters"].(map[string]any)
	if params["phones"] != "+15551230001,+18005550100" {
		t.Fatalf("parameters=%v", params)
	}
	if _, ok := params["arguments"]; ok {
		t.Fatal("preview substituted a synthetic arguments parameter")
	}
	if factoryCalls != 0 {
		t.Fatal("dry-run constructed or used an API client")
	}
}

func TestSMSendersPreflightRequiresDestination(t *testing.T) {
	cmd := NewSMSCmd(func(context.Context) SMSClient { t.Fatal("factory called before validation"); return nil })
	_, err := testDryRunRoot(cmd, "sms", "senders")
	if err == nil || !strings.Contains(err.Error(), "--phones is required") {
		t.Fatalf("error=%v", err)
	}
}

func TestStatisticsPreflightIncludesValidatedIntegerSIP(t *testing.T) {
	cmd := NewStatisticsCmd(func() *client.Client { t.Fatal("factory called during dry-run"); return nil })
	result, err := testDryRunRoot(cmd, "statistics", "--sip", "42", "--start", "2026-01-01 00:00:00")
	if err != nil {
		t.Fatal(err)
	}
	params := result["parameters"].(map[string]any)
	if params["sip"] != "42" || params["start"] != "2026-01-01 00:00:00" {
		t.Fatalf("parameters=%v", params)
	}
}

func TestPBXPreflightUsesWireQueryParameterName(t *testing.T) {
	cmd := NewPBXCmd(func() *client.Client { t.Fatal("factory called during dry-run"); return nil })
	result, err := testDryRunRoot(cmd, "pbx", "info", "--pbx-id", "pbx-7", "--numbers", "123,456")
	if err != nil {
		t.Fatal(err)
	}
	params := result["parameters"].(map[string]any)
	if params["pbx_id"] != "pbx-7" || params["numbers"] != "123,456" {
		t.Fatalf("parameters=%v", params)
	}
	if _, ok := params["pbx-id"]; ok {
		t.Fatal("preview emitted flag spelling instead of API parameter")
	}
}

func TestWebhookPreflightIncludesVerificationRead(t *testing.T) {
	cmd := NewSMSCmd(func(context.Context) SMSClient { t.Fatal("factory called during dry-run"); return nil })
	result, err := testDryRunRoot(cmd, "sms", "set-webhook", "https://synthetic.example/callback", "--port", "8081")
	if err != nil {
		t.Fatal(err)
	}
	requests := result["requests"].([]any)
	if len(requests) != 4 {
		t.Fatalf("requests=%v", requests)
	}
	last := requests[3].(map[string]any)
	if last["method"] != "GET" || last["path"] != "/v1/pbx/webhooks/" {
		t.Fatalf("verification request=%v", last)
	}
}

func TestPhoneListPreflightSeparatesLocalFilterFromWireParameters(t *testing.T) {
	cmd := NewPhoneCmd(func() *client.Client { t.Fatal("factory called during dry-run"); return nil })
	result, err := testDryRunRoot(cmd, "phone", "list", "15551230001")
	if err != nil {
		t.Fatal(err)
	}
	params := result["parameters"].(map[string]any)
	if len(params) != 0 {
		t.Fatalf("wire parameters=%v; direct-number filters are local", params)
	}
	local := result["local_filter"].(map[string]any)
	if local["numbers"] != "15551230001" {
		t.Fatalf("local filter=%v", local)
	}
}
