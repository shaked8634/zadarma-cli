package client

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/zadarma/zadarma-cli/internal/auth"
)

func TestGetSMSTemplatesSignsExactQueryAndPreservesTemplateText(t *testing.T) {
	params := url.Values{"skip": {"7"}, "limit": {"10"}, "language": {"fr"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sms/templates/" {
			t.Errorf("path=%s", r.URL.Path)
		}
		if r.URL.Query().Encode() != params.Encode() {
			t.Errorf("query=%s", r.URL.Query().Encode())
		}
		want := auth.NewSigner("key", "secret").AuthHeader("/v1/sms/templates/", params)
		if got := r.Header.Get("Authorization"); got != want {
			t.Errorf("authorization mismatch: got %q want %q", got, want)
		}
		_, _ = fmt.Fprint(w, `{"list":[{"cath_id":"cat-1","title":"General","templates":[{"id":"tpl-2","text":"Привет {$name} — 你好"}]}]}`)
	}))
	defer server.Close()
	c := NewClient("key", "secret", false, false)
	c.baseURL = server.URL + "/v1"
	got, err := c.GetSMSTemplates("fr", 7, 10)
	if err != nil {
		t.Fatal(err)
	}
	list := got["list"].([]interface{})
	cat := list[0].(map[string]interface{})
	tpl := cat["templates"].([]interface{})[0].(map[string]interface{})
	if cat["cath_id"] != "cat-1" || tpl["id"] != "tpl-2" || tpl["text"] != "Привет {$name} — 你好" {
		t.Fatalf("template altered: %#v", got)
	}
}

func TestSendSMSWithLanguagePartialDeniedAndLegacyCall(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if r.PostForm.Get("language") != "" && r.PostForm.Get("language") != "de" {
			t.Errorf("language=%q", r.PostForm.Get("language"))
		}
		if r.PostForm.Get("message") != "50% off — привет {$name}" {
			t.Errorf("message was changed: %q", r.PostForm.Get("message"))
		}
		_, _ = fmt.Fprint(w, `{"status":"success","messages":1,"cost":0.2,"currency":"EUR","sms_detalization":[{"number":"14155550001"}],"denied_numbers":[{"number":"14155550002","message":"blocked<br>reason"}]}`)
	}))
	defer server.Close()
	c := NewClient("key", "secret", false, false)
	c.baseURL = server.URL + "/v1"
	result, err := c.SendSMSWithLanguage("14155550001,14155550002", "50% off — привет {$name}", "", "de")
	if err != nil {
		t.Fatal(err)
	}
	if result["outcome"] != "partial" || result["accepted_recipients"] != 1 || result["denied_recipients"] != 1 {
		t.Fatalf("unexpected result: %#v", result)
	}
	if result["messages"] != float64(1) {
		t.Fatalf("provider result fields not preserved: %#v", result)
	}
	denied := result["denied_numbers"].([]interface{})[0].(map[string]interface{})
	if denied["message"] != "blocked&lt;br&gt;reason" {
		t.Fatalf("reason not escaped: %#v", denied["message"])
	}
	if _, err := c.SendSMS("14155550001", "50% off — привет {$name}", ""); err != nil {
		t.Fatalf("legacy SendSMS call: %v", err)
	}
}

func TestSendSMSTransportErrorIsUncertainAndNeverRetried(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Fatal("unexpected server call") }))
	endpoint := server.URL
	server.Close()
	c := NewClientForEndpoint("synthetic-key", "synthetic-secret", false, endpoint)
	_, err := c.SendSMS("14155550001", "test", "")
	if err == nil || !strings.Contains(err.Error(), "outcome uncertain") {
		t.Fatalf("expected uncertain outcome, got %v", err)
	}
	se, ok := err.(*SourceError)
	if !ok || se.Kind != ErrorRuntime {
		t.Fatalf("unexpected error type: %T %v", err, err)
	}
}

func TestSMSHTTPFailuresExposeBoundedReasonAndRateLimit(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		kind   ErrorKind
		reason string
	}{
		{400, `{"status":"error","message":"bad <request>"}`, ErrorProvider, "bad &lt;request&gt;"},
		{429, `{"message":"slow down"}`, ErrorRateLimit, "slow down"},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status); _, _ = fmt.Fprint(w, tc.body) }))
			defer server.Close()
			c := NewClient("key", "secret", false, false)
			c.baseURL = server.URL + "/v1"
			_, err := c.SendSMS("14155550001", "Hi", "")
			if err == nil {
				t.Fatal("expected error")
			}
			se, ok := err.(*SourceError)
			if !ok || se.Kind != tc.kind {
				t.Fatalf("error=%T %v", err, err)
			}
			if len(err.Error()) > 300 || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("reason missing or unbounded: %q", err.Error())
			}
		})
	}
}

// TestSendSMS tests the SendSMS endpoint.
func TestSendSMS(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sms/send/" {
			t.Errorf("Expected path /v1/sms/send/, got %s", r.URL.Path)
		}

		if r.Method != http.MethodPost {
			t.Errorf("Expected POST method, got %s", r.Method)
		}

		if err := r.ParseForm(); err != nil {
			t.Fatalf("failed to parse form: %v", err)
		}

		if r.PostForm.Get("number") != "+14155555555" {
			t.Errorf("Expected number +14155555555, got %s", r.PostForm.Get("number"))
		}

		if r.PostForm.Get("message") != "Hello World" {
			t.Errorf("Expected message 'Hello World', got %s", r.PostForm.Get("message"))
		}
		if r.PostForm.Get("sender") != "Brand" {
			t.Errorf("sender=%q", r.PostForm.Get("sender"))
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// Return the full response (what the real API returns)
		_, _ = w.Write([]byte(`{
			"status":"success",
			"messages":1,
			"cost":0.2,
			"currency":"EUR",
			"sms_detalization":[{"callerid":"+14155555555","number":"14155555555","cost":0.2,"parts":1,"message":"Hello World"}]
		}`))
	}))
	defer server.Close()

	client := NewClient("test_key", "test_secret", false, false)
	client.baseURL = server.URL + "/v1"

	result, err := client.SendSMS("+14155555555", "Hello World", "Brand")
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	// Verify full response is returned
	if result["status"] != "success" {
		t.Errorf("Expected status success, got %v", result["status"])
	}

	if messages, ok := result["messages"].(float64); !ok || messages != 1 {
		t.Errorf("Expected messages 1, got %v", result["messages"])
	}

	if cost, ok := result["cost"].(float64); !ok || cost != 0.2 {
		t.Errorf("Expected cost 0.2, got %v", result["cost"])
	}
}

// TestGetSMSSenders tests the GetSMSSenders endpoint.
func TestGetSMSSenders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sms/senderid/" {
			t.Errorf("Expected path /v1/sms/senderid/, got %s", r.URL.Path)
		}

		if r.URL.Query().Get("phones") != "+14155555555" {
			t.Errorf("Expected phones +14155555555, got %s", r.URL.Query().Get("phones"))
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"status":"success",
			"data":[
				{"sender_id":"Zadarma","type":"alpha"},
				{"sender_id":"14155551111","type":"number"}
			]
		}`))
	}))
	defer server.Close()

	client := NewClient("test_key", "test_secret", false, false)
	client.baseURL = server.URL + "/v1"

	senders, err := client.GetSMSSenders("+14155555555")
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	if len(senders) != 2 {
		t.Errorf("Expected 2 senders, got %d", len(senders))
	}

	if senders[0]["sender_id"] != "Zadarma" {
		t.Errorf("Expected sender_id Zadarma, got %v", senders[0]["sender_id"])
	}
}
