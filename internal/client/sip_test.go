package client

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/zadarma/zadarma-cli/internal/auth"
)

func TestSIPForwardingProviderContracts(t *testing.T) {
	requests := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "application/json")
		switch requests {
		case 1:
			if r.Method != "GET" || r.URL.Path != "/v1/sip/redirection/" || r.URL.Query().Get("id") != "10001" {
				t.Errorf("GET request: %s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
			}
			_, _ = io.WriteString(w, `{"status":"success","info":[{"sip_id":"10001","status":"on","condition":"unavailable","destination":"phone","destination_value":"14155550123"}]}`)
		case 2, 3:
			if r.Method != http.MethodPut || r.URL.Path != "/v1/sip/redirection/" {
				t.Errorf("PUT request: %s %s", r.Method, r.URL.Path)
			}
			body, _ := io.ReadAll(r.Body)
			form, err := url.ParseQuery(string(body))
			if err != nil {
				t.Fatal(err)
			}
			var expected url.Values
			if requests == 2 {
				expected = url.Values{"id": {"10001"}, "status": {"off"}}
			} else {
				expected = url.Values{"id": {"10001"}, "type": {"phone"}, "number": {"14155550123"}, "condition": {"always"}}
			}
			if form.Encode() != expected.Encode() {
				t.Errorf("form=%v want=%v", form, expected)
			}
			_, _ = io.WriteString(w, `{"status":"success","current_status":"off"}`)
		}
	}))
	defer ts.Close()
	c := NewClientForEndpoint("synthetic-key", "synthetic-secret", false, ts.URL)
	rows, err := c.GetSIPRedirections("10001")
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	if _, err = c.SetSIPForwardingStatus("10001", "off"); err != nil {
		t.Fatal(err)
	}
	if _, err = c.SetSIPForwardingDestination("10001", "14155550123", "always"); err != nil {
		t.Fatal(err)
	}
	if requests != 3 {
		t.Fatalf("requests=%d", requests)
	}
}

func TestRoutingAndForwardingRejectInvalidInputsBeforeNetwork(t *testing.T) {
	var requests int
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		_, _ = io.WriteString(w, `{"status":"success"}`)
	}))
	defer ts.Close()
	c := NewClientForEndpoint("synthetic-key", "synthetic-secret", false, ts.URL)
	if _, err := c.SetDirectNumberSIP("14155550123", "bad?destination"); err == nil {
		t.Fatal("expected invalid SIP destination ID")
	}
	if _, err := c.SetSIPForwardingStatus("10001", "maybe"); err == nil {
		t.Fatal("expected invalid forwarding status")
	}
	if _, err := c.SetSIPForwardingDestination("10001", "14155550123", "busy"); err == nil {
		t.Fatal("expected invalid forwarding condition")
	}
	if _, err := c.GetSIPRedirections("bad#id"); err == nil {
		t.Fatal("expected invalid SIP ID")
	}
	if requests != 0 {
		t.Fatalf("invalid inputs issued %d requests", requests)
	}
}

// TestGetSIPs tests the GetSIPs endpoint.
func TestGetSIPs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sip/" {
			t.Errorf("Expected path /v1/sip/, got %s", r.URL.Path)
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"status":"success",
			"sips":[
				{"id":"123456","display_name":"SIP","lines":3},
				{"id":"649223","display_name":"SIP2","lines":2}
			],
			"left":5
		}`))
	}))
	defer server.Close()

	client := NewClient("test_key", "test_secret", false, false)
	client.baseURL = server.URL + "/v1"

	sips, err := client.GetSIPs()
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	if len(sips) != 2 {
		t.Errorf("Expected 2 SIPs, got %d", len(sips))
	}

	if sips[0]["id"] != "123456" {
		t.Errorf("Expected id 123456, got %v", sips[0]["id"])
	}

	if sips[0]["display_name"] != "SIP" {
		t.Errorf("Expected display_name SIP, got %v", sips[0]["display_name"])
	}
}

func TestSetSipCallerIDUsesProviderContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/v1/sip/callerid/" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if r.PostForm.Get("id") != "sip-1" || r.PostForm.Get("number") != "+12345" {
			t.Errorf("form = %v", r.PostForm)
		}
		params := url.Values{"id": {"sip-1"}, "number": {"+12345"}}
		want := auth.NewSigner("test_key", "test_secret").AuthHeader("/v1/sip/callerid/", params)
		if r.Header.Get("Authorization") != want {
			t.Errorf("signature header mismatch")
		}
		_, _ = w.Write([]byte(`{"status":"success","caller_id":"+12345"}`))
	}))
	defer server.Close()
	c := NewClient("test_key", "test_secret", false, false)
	c.baseURL = server.URL + "/v1"
	if _, err := c.SetSipCallerID("sip-1", "+12345"); err != nil {
		t.Fatal(err)
	}
}

// TestGetSIPStatus tests the GetSIPStatus endpoint.
func TestGetSIPStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sip/user1/status/" {
			t.Errorf("Expected path /v1/sip/user1/status/, got %s", r.URL.Path)
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"status":"success",
			"sip":"user1",
			"is_online":"true"
		}`))
	}))
	defer server.Close()

	client := NewClient("test_key", "test_secret", false, false)
	client.baseURL = server.URL + "/v1"

	isOnline, err := client.GetSIPStatus("user1")
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	if !isOnline {
		t.Errorf("Expected is_online true, got %v", isOnline)
	}
}

func TestGetSIPStatusRejectsPathInjectionBeforeRequest(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"status":"success","is_online":"true"}`))
	}))
	defer server.Close()
	c := NewClientForEndpoint("synthetic-key", "synthetic-secret", false, server.URL)
	for _, id := range []string{"sip/other", "sip?status=online", "sip#fragment", "sip%2fother"} {
		if _, err := c.GetSIPStatus(id); err == nil {
			t.Errorf("id %q accepted", id)
		}
	}
	if calls != 0 {
		t.Fatalf("provider request count=%d, want zero", calls)
	}
}
