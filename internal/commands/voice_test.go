package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestVoiceServeDryRunJSONIsOffline(t *testing.T) {
	cmd := NewVoiceCmd(func() (string, string) { t.Fatal("credentials should not be read in dry-run"); return "", "" })
	root := &cobra.Command{Use: "zadarma-cli", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().String("output", "json", "")
	root.PersistentFlags().Bool("dry-run", true, "")
	root.AddCommand(cmd)
	root.SetArgs([]string{"voice", "serve", "--registrar", "127.0.0.1:5060", "--advertise-ip", "127.0.0.1", "--media-bind-ip", "127.0.0.1", "--greeting-wav", "synthetic.wav"})
	var out bytes.Buffer
	root.SetOut(&out)
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("preview is not JSON: %v: %s", err, out.String())
	}
	if payload["network_calls"] != false || payload["file_read"] != false || payload["max_concurrent_calls"] != float64(1) {
		t.Fatalf("unexpected preview: %v", payload)
	}
}

func TestVoiceServeDryRunValidatesRegistrarBeforePreview(t *testing.T) {
	cmd := NewVoiceCmd(nil)
	root := &cobra.Command{Use: "zadarma-cli", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().Bool("dry-run", true, "")
	root.AddCommand(cmd)
	root.SetArgs([]string{"voice", "serve", "--registrar", "host:70000", "--advertise-ip", "127.0.0.1", "--greeting-wav", "synthetic.wav"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "registrar port") {
		t.Fatalf("error=%v", err)
	}
}

func TestVoiceDialDryRunShowsNormalizedBillableIntentWithoutResources(t *testing.T) {
	cmd := NewVoiceCmd(func() (string, string) { t.Fatal("credentials should not be read during dry-run"); return "", "" })
	root := &cobra.Command{Use: "zadarma-cli", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().String("output", "json", "")
	root.PersistentFlags().Bool("dry-run", true, "")
	root.AddCommand(cmd)
	root.SetArgs([]string{"voice", "dial", "--to", "+1 (415) 555-0123", "--server", "127.0.0.1:5060", "--advertise-ip", "127.0.0.1", "--media-bind-ip", "127.0.0.1", "--greeting-wav", "missing-local-fixture.wav", "--deadline", "3s"})
	var out bytes.Buffer
	root.SetOut(&out)
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("invalid JSON preview: %v: %s", err, out.String())
	}
	if payload["destination"] != "+14155550123" || payload["billable_intent"] != true || payload["network_calls"] != false || payload["sockets_opened"] != false || payload["file_read"] != false || payload["auto_redial"] != false {
		t.Fatalf("unexpected dial preview: %v", payload)
	}
}

func TestVoiceDialDryRunRejectsDestinationAndDeadline(t *testing.T) {
	for _, args := range [][]string{
		{"voice", "dial", "--to", "12345678#", "--server", "127.0.0.1:5060", "--advertise-ip", "127.0.0.1", "--greeting-wav", "greeting.wav"},
		{"voice", "dial", "--to", "+14155550123", "--server", "127.0.0.1:5060", "--advertise-ip", "127.0.0.1", "--greeting-wav", "greeting.wav", "--deadline", "0s"},
		{"voice", "dial", "--to", "+14155550123", "--server", "../host:5060", "--advertise-ip", "127.0.0.1", "--greeting-wav", "greeting.wav"},
	} {
		cmd := NewVoiceCmd(nil)
		root := &cobra.Command{Use: "zadarma-cli", SilenceErrors: true, SilenceUsage: true}
		root.PersistentFlags().Bool("dry-run", true, "")
		root.AddCommand(cmd)
		root.SetArgs(args)
		if err := root.Execute(); err == nil {
			t.Fatalf("expected validation error for %v", args)
		}
	}
}

func TestConversationModesPreviewOfflineForBothCallDirections(t *testing.T) {
	for _, args := range [][]string{
		{"voice", "serve", "--registrar", "127.0.0.1:5060", "--advertise-ip", "127.0.0.1", "--media-bind-ip", "127.0.0.1", "--greeting-wav", "unused.wav", "--mode", "conversation", "--provider", "synthetic"},
		{"voice", "dial", "--to", "+14155550123", "--server", "127.0.0.1:5060", "--advertise-ip", "127.0.0.1", "--media-bind-ip", "127.0.0.1", "--greeting-wav", "unused.wav", "--mode", "conversation", "--provider", "synthetic"},
	} {
		cmd := NewVoiceCmd(func() (string, string) { t.Fatal("dry-run read SIP credentials"); return "", "" })
		root := &cobra.Command{Use: "zadarma-cli", SilenceErrors: true, SilenceUsage: true}
		root.PersistentFlags().String("output", "json", "")
		root.PersistentFlags().Bool("dry-run", true, "")
		root.AddCommand(cmd)
		root.SetArgs(args)
		var out bytes.Buffer
		root.SetOut(&out)
		if err := root.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		var payload map[string]any
		if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
			t.Fatalf("invalid preview for %v: %v", args, err)
		}
		if payload["mode"] != "conversation" || payload["provider"] != "synthetic" || payload["network_calls"] != false || payload["file_read"] != false {
			t.Fatalf("unsafe or incomplete preview for %v: %v", args, payload)
		}
	}
}
