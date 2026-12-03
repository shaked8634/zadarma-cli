package client

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

// TestGetBalance tests the GetBalance endpoint.
func TestGetBalance(t *testing.T) {
	// Mock server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/info/balance/" {
			t.Errorf("Expected path /v1/info/balance/, got %s", r.URL.Path)
		}

		// Check authorization header exists
		if r.Header.Get("Authorization") == "" {
			t.Error("Authorization header is missing")
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"success","balance":123.45,"currency":"USD"}`))
	}))
	defer server.Close()

	client := NewClient("test_key", "test_secret", false, false)
	client.baseURL = server.URL + "/v1"

	balance, currency, err := client.GetBalance()
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	if balance != 123.45 {
		t.Errorf("Expected balance 123.45, got %v", balance)
	}

	if currency != "USD" {
		t.Errorf("Expected currency USD, got %s", currency)
	}
}

func TestDebugOutputRedactsCredentialsAndSMSValues(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","message":"response-secret"}`))
	}))
	defer server.Close()
	c := NewClient("key-secret-marker", "api-secret-marker", true, false)
	c.baseURL = server.URL + "/v1"
	old := os.Stderr
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = write
	_, callErr := c.SendSMS("phone-marker", "message-marker", "sender-marker")
	_ = write.Close()
	os.Stderr = old
	if callErr != nil {
		t.Fatal(callErr)
	}
	logs, err := io.ReadAll(read)
	_ = read.Close()
	if err != nil {
		t.Fatal(err)
	}
	signature := c.signer.Sign("/v1/sms/send/", url.Values{"number": {"phone-marker"}, "message": {"message-marker"}, "sender": {"sender-marker"}})
	for _, marker := range []string{"key-secret-marker", "api-secret-marker", signature, "phone-marker", "message-marker", "sender-marker", "response-secret"} {
		if strings.Contains(string(logs), marker) {
			t.Fatalf("debug logs leaked %q", marker)
		}
	}
}

func TestProviderFailureIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(http.StatusTooManyRequests) }))
	defer server.Close()
	c := NewClient("key", "secret", false, false)
	c.baseURL = server.URL + "/v1"
	if _, err := c.SendSMS("synthetic-number", "synthetic-message", ""); err == nil {
		t.Fatal("expected provider error")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("request count = %d, want one", got)
	}
}

// TestGetSIPs tests the GetSIPs endpoint.
// (Moved to sip_test.go)

// TestGetSIPStatus tests the GetSIPStatus endpoint.
// (Moved to sip_test.go)

// TestGetDIDs tests the GetDirectNumbers endpoint for fetching all numbers.
// (Moved to phone_test.go)

// TestGetDIDsByNumber tests the GetDirectNumbers endpoint for fetching specific numbers.
// (Moved to phone_test.go)

// TestGetDIDsByMultipleNumbers tests the GetDirectNumbers endpoint for fetching multiple specific numbers.
// (Moved to phone_test.go)
// TestSendSMS tests the SendSMS endpoint.
// (Moved to sms_test.go)

// TestGetSMSSenders tests the GetSMSSenders endpoint.
// (Moved to sms_test.go)

// TestGetPrice tests the GetPrice endpoint.
func TestGetPrice(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/info/price/" {
			t.Errorf("Expected path /v1/info/price/, got %s", r.URL.Path)
		}

		if r.URL.Query().Get("number") != "+14155555555" {
			t.Errorf("Expected number +14155555555, got %s", r.URL.Query().Get("number"))
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
            "status":"success",
            "data":{"price":"0.050","currency":"USD"}
        }`))
	}))
	defer server.Close()

	client := NewClient("test_key", "test_secret", false, false)
	client.baseURL = server.URL + "/v1"

	data, err := client.GetPrice("+14155555555")
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	if data["price"] != "0.050" {
		t.Errorf("Expected price 0.050, got %v", data["price"])
	}

	if data["currency"] != "USD" {
		t.Errorf("Expected currency USD, got %v", data["currency"])
	}
}

// TestSendSMS tests the SendSMS endpoint.
// (Moved to sms_test.go)

// TestGetSMSSenders tests the GetSMSSenders endpoint.
// (Moved to sms_test.go)

// TestGetPBXInfo tests the GetPBXInfo endpoint.
// (Moved to pbx_test.go)
