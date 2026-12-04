package commands

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/zadarma/zadarma-cli/internal/inbox"
)

type failingInbox struct{}

func (failingInbox) Append(context.Context, inbox.Message) (inbox.Message, error) {
	return inbox.Message{}, errors.New("synthetic disk full")
}

func TestSMSHandlerAuthenticatedDecodedFormAndEcho(t *testing.T) {
	const secret = "synthetic-secret"
	const result = `{"caller_id":"+123","caller_did":"555","text":"plus + percent % and 日本語"}`
	var got string
	h := newSMSHandler(secret, true, func(line string) { got = line }, nil)
	form := url.Values{"event": {"SMS"}, "result": {result}}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// Independently generated with Python's hmac/hashlib/base64 modules.
	req.Header.Set("Signature", "OWVmMzA2ZjE3YzU5YTdiODE4ZDUxMDg0NmY2NGM0NGIzZDk3OTgzZA==")
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, req)
	if rw.Code != http.StatusOK {
		t.Fatalf("status = %d body=%q", rw.Code, rw.Body.String())
	}
	if !strings.Contains(got, `"event":"SMS"`) || !strings.Contains(got, "日本語") || !strings.Contains(got, "+123") {
		t.Fatalf("unexpected event: %s", got)
	}
	echo := httptest.NewRecorder()
	h.ServeHTTP(echo, httptest.NewRequest(http.MethodGet, "/?zd_echo=a%2Bb%25", nil))
	if echo.Body.String() != "a+b%" {
		t.Fatalf("echo body = %q", echo.Body.String())
	}
}

func TestSMSHandlerEmitsOnlySMSAndEscapesControls(t *testing.T) {
	emitted := make(chan string, 2)
	h := newSMSHandler("secret", true, func(s string) { emitted <- s }, nil)
	other := `{"text":"ignored"}`
	postForm := func(event, result string) *httptest.ResponseRecorder {
		form := url.Values{"event": {event}, "result": {result}}
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
		req.Header.Set("Signature", smsSignature("secret", result))
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, req)
		return rw
	}
	if rw := postForm("NOT_SMS", other); rw.Code != http.StatusNotImplemented {
		t.Fatalf("non-SMS status=%d", rw.Code)
	}
	if len(emitted) != 0 {
		t.Fatal("non-SMS event was emitted")
	}
	malicious := `{"text":"before\u001b[31mafter"}`
	if rw := postForm("SMS", malicious); rw.Code != http.StatusOK {
		t.Fatalf("SMS status=%d", rw.Code)
	}
	line := <-emitted
	if strings.Contains(line, "\x1b") || !strings.Contains(line, `\u001b`) {
		t.Fatalf("control character not JSON-escaped: %q", line)
	}
}

func TestSMSHandlerRejectsMissingWrongAndOversized(t *testing.T) {
	h := newSMSHandler("secret", true, nil, nil)
	for _, tc := range []struct {
		name   string
		header string
		body   string
		status int
	}{
		{"missing signature", "", "event=SMS&result=%7B%7D", http.StatusUnauthorized},
		{"wrong signature", base64.StdEncoding.EncodeToString([]byte("bad")), "event=SMS&result=%7B%7D", http.StatusUnauthorized},
		{"oversized", "", strings.Repeat("x", maxSMSWebhookBody+1), http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
			req.Header.Set("Signature", tc.header)
			rw := httptest.NewRecorder()
			h.ServeHTTP(rw, req)
			if rw.Code != tc.status {
				t.Fatalf("status=%d want=%d", rw.Code, tc.status)
			}
		})
	}
}

func TestSMSHandlerConcurrentDeliveries(t *testing.T) {
	const secret = "secret"
	result := `{"text":"hi"}`
	form := url.Values{"event": {"SMS"}, "result": {result}}
	store, err := inbox.Open(t.TempDir()+"/private/concurrent.db", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	var got []string
	var mu sync.Mutex
	h := newSMSHandlerWithInbox(secret, true, func(line string) { mu.Lock(); got = append(got, line); mu.Unlock() }, nil, store)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
			req.Header.Set("Signature", smsSignature(secret, result))
			rw := httptest.NewRecorder()
			h.ServeHTTP(rw, req)
			if rw.Code != http.StatusOK {
				t.Errorf("status=%d", rw.Code)
			}
		}()
	}
	wg.Wait()
	if len(got) != 20 {
		t.Fatalf("events=%d want=20", len(got))
	}
	page, err := store.List(context.Background(), 0, 25)
	if err != nil || len(page.Messages) != 20 {
		t.Fatalf("stored arrivals=%d err=%v", len(page.Messages), err)
	}
}

func TestSMSHandlerCommitsBeforeSuccessAndExposesStorageFailure(t *testing.T) {
	store, err := inbox.Open(t.TempDir()+"/private/mail.db", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	result := `{"caller_id":"+15550001","caller_did":"+15559999","text":"persist me"}`
	form := url.Values{"event": {"SMS"}, "result": {result}}
	accepted := false
	h := newSMSHandlerWithInbox("secret", true, func(string) {
		page, err := store.List(context.Background(), 0, 10)
		if err != nil {
			t.Error(err)
		}
		if len(page.Messages) != 1 {
			t.Errorf("accept ran before commit: %+v", page)
		}
		accepted = true
	}, nil, store)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Signature", smsSignature("secret", result))
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, req)
	if rw.Code != http.StatusOK || !accepted {
		t.Fatalf("status=%d accepted=%t body=%q", rw.Code, accepted, rw.Body.String())
	}
	failHandler := newSMSHandlerWithInbox("secret", true, func(string) { t.Error("failed storage was emitted as accepted") }, nil, failingInbox{})
	req = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Signature", smsSignature("secret", result))
	rw = httptest.NewRecorder()
	failHandler.ServeHTTP(rw, req)
	if rw.Code != http.StatusInternalServerError {
		t.Fatalf("storage failure status=%d body=%q", rw.Code, rw.Body.String())
	}
}

func TestEventHandlerAcceptOtherHooks(t *testing.T) {
	result := `{"caller_id":"+100","duration":3}`
	post := func(h http.Handler, event, sig string) int {
		form := url.Values{"event": {event}, "result": {result}}
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Signature", sig)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	var got []string
	on := newEventHandler("secret", true, func(l string) { got = append(got, l) }, nil, nil, true)
	if code := post(on, "SPEECH_RECOGNITION", smsSignature("secret", result)); code != http.StatusOK {
		t.Fatalf("accepted event: got %d", code)
	}
	if len(got) != 1 || got[0] != `{"event":"SPEECH_RECOGNITION","result":{"caller_id":"+100","duration":3}}` {
		t.Fatalf("emitted %v", got)
	}
	if code := post(on, "SPEECH_RECOGNITION", smsSignature("wrong", result)); code != http.StatusUnauthorized {
		t.Fatalf("unsigned event: got %d", code)
	}
	off := newEventHandler("secret", true, nil, nil, nil, false)
	if code := post(off, "SPEECH_RECOGNITION", smsSignature("secret", result)); code != http.StatusNotImplemented {
		t.Fatalf("default must reject non-SMS: got %d", code)
	}
}
