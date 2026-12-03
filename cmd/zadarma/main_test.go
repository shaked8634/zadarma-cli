package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zadarma/zadarma-cli/internal/client"
)

func TestClassifyExitCodes(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code int
		kind string
	}{
		{"usage", errors.New("invalid input"), 1, "usage"},
		{"runtime", client.WrapError(client.ErrorRuntime, errors.New("network unavailable")), 2, "runtime"},
		{"provider", client.WrapError(client.ErrorProvider, errors.New("provider failed")), 3, "provider"},
		{"rate limit", client.WrapError(client.ErrorRateLimit, errors.New("limited")), 4, "rate_limit"},
		{"status wording remains usage", errors.New("invalid status argument"), 1, "usage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, kind := classify(tc.err)
			if code != tc.code || kind != tc.kind {
				t.Fatalf("classify = %d/%s, want %d/%s", code, kind, tc.code, tc.kind)
			}
		})
	}
}

func TestMalformedProviderJSONUsesProviderErrorAtCLIOutputBoundary(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("{")) }))
	defer provider.Close()
	c := client.NewClientForEndpoint("synthetic-key", "synthetic-secret", false, provider.URL)
	_, _, err := c.GetBalance()
	if err == nil {
		t.Fatal("expected malformed response error")
	}
	var stderr strings.Builder
	if code := writeCLIError(&stderr, "json", err); code != 3 {
		t.Fatalf("exit code = %d, want provider 3", code)
	}
	var payload map[string]string
	if err := json.Unmarshal([]byte(stderr.String()), &payload); err != nil {
		t.Fatalf("invalid JSON error response: %v: %s", err, stderr.String())
	}
	if payload["error_type"] != "provider" || payload["message"] == "" {
		t.Fatalf("unexpected CLI error: %v", payload)
	}
}
