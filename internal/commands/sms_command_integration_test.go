package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/zadarma/zadarma-cli/internal/client"
)

const (
	integrationAPIKey = "synthetic-api-key"
	integrationSecret = "synthetic-api-secret"
	echoValue         = "echo+literal%"
)

type smsProvider struct {
	t                 *testing.T
	mu                sync.Mutex
	url               string
	enabled           bool
	otherHooks        map[string]bool
	requests          []string
	challengeOK       bool
	registered        chan struct{}
	blockRegistration bool
	skipEcho          bool
	failHooks         bool
	failFinal         bool
	gets              int
}

func newSMSProvider(t *testing.T, currentURL string, enabled bool) (*smsProvider, *httptest.Server) {
	p := &smsProvider{t: t, url: currentURL, enabled: enabled, otherHooks: map[string]bool{}, registered: make(chan struct{}), failHooks: false}
	s := httptest.NewServer(http.HandlerFunc(p.serveHTTP))
	return p, s
}

func (p *smsProvider) serveHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.requests = append(p.requests, r.Method+" "+r.URL.Path)
	if r.Method == http.MethodGet {
		p.gets++
	}
	if r.URL.Path == "/v1/pbx/webhooks/" && r.Method == http.MethodGet {
		urlValue, enabled, gets := p.url, p.enabled, p.gets
		failFinal := p.failFinal && gets > 1
		hooks := map[string]bool{"sms": enabled}
		for name, active := range p.otherHooks {
			hooks[name] = active
		}
		p.mu.Unlock()
		if failFinal {
			_, _ = w.Write([]byte("{"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "url": urlValue, "hooks": hooks})
		return
	}
	if r.URL.Path == "/v1/pbx/webhooks/url/" && r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			p.mu.Unlock()
			http.Error(w, "bad form", 400)
			return
		}
		callback := r.PostForm.Get("url")
		p.url = callback
		block, skipEcho := p.blockRegistration, p.skipEcho
		select {
		case <-p.registered:
		default:
			close(p.registered)
		}
		p.mu.Unlock()
		if block {
			<-r.Context().Done()
			return
		}
		if !skipEcho {
			p.exerciseCallback(callback)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"success","data":{}}`)
		return
	}
	if r.URL.Path == "/v1/pbx/webhooks/hooks/" && r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			p.mu.Unlock()
			http.Error(w, "bad form", 400)
			return
		}
		fail := p.failHooks
		if !fail {
			for _, name := range webhookEventNames {
				if value := r.PostForm.Get(name); value != "" {
					if name == "sms" {
						p.enabled = value == "true"
					} else {
						p.otherHooks[name] = value == "true"
					}
				}
			}
		}
		p.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if fail {
			_, _ = io.WriteString(w, `{"status":"error","message":"synthetic hook failure"}`)
			return
		}
		_, _ = io.WriteString(w, `{"status":"success","data":{"sms":"true"}}`)
		return
	}
	if r.URL.Path == "/v1/pbx/webhooks/url/" && r.Method == http.MethodDelete {
		p.url = ""
		p.mu.Unlock()
		_, _ = io.WriteString(w, `{"status":"success","url":""}`)
		return
	}
	p.mu.Unlock()
	http.NotFound(w, r)
}

func (p *smsProvider) exerciseCallback(callback string) {
	u, err := url.Parse(callback)
	if err != nil {
		p.t.Errorf("callback URL parse: %v", err)
		return
	}
	q := u.Query()
	q.Set("zd_echo", echoValue)
	u.RawQuery = q.Encode()
	resp, err := http.Get(u.String())
	if err != nil {
		p.t.Errorf("challenge GET: %v", err)
		return
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != echoValue || !strings.Contains(resp.Header.Get("Content-Type"), "text/plain") {
		p.t.Errorf("challenge reply status=%d content-type=%q body=%q", resp.StatusCode, resp.Header.Get("Content-Type"), string(body))
		return
	}
	p.mu.Lock()
	p.challengeOK = true
	p.mu.Unlock()

	result := `{"caller_id":"+15551230001","caller_did":"+18005550100","text":"synthetic + percent % 日本語"}`
	form := url.Values{"event": {"SMS"}, "result": {result}}
	req, err := http.NewRequest(http.MethodPost, callback, strings.NewReader(form.Encode()))
	if err != nil {
		p.t.Errorf("callback request: %v", err)
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Signature", smsSignature(integrationSecret, result))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		p.t.Errorf("SMS POST: %v", err)
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		p.t.Errorf("SMS POST status=%d", resp.StatusCode)
	}
}

func (p *smsProvider) snapshot() (string, bool, []string, bool, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.url, p.enabled, append([]string(nil), p.requests...), p.challengeOK, p.gets
}

func freeLoopbackPort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return strconv.Itoa(port)
}

type runningSMSCommand struct {
	cancel       context.CancelFunc
	done         <-chan error
	read         *os.File
	write        *os.File
	oldStdout    *os.File
	finished     bool
	doneConsumed bool
	result       error
}

func startSMSCommand(t *testing.T, providerURL string, args ...string) *runningSMSCommand {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = write
	done := make(chan error, 1)
	go func() {
		root := &cobra.Command{Use: "zadarma-cli", SilenceErrors: true, SilenceUsage: true}
		root.PersistentFlags().String("output", "json", "")
		root.PersistentFlags().Bool("dry-run", false, "")
		root.AddCommand(NewSMSCmd(func(ctx context.Context) SMSClient {
			return client.NewClientForEndpoint(integrationAPIKey, integrationSecret, false, providerURL).WithContext(ctx)
		}))
		root.SetArgs(args)
		done <- root.ExecuteContext(ctx)
	}()
	run := &runningSMSCommand{cancel: cancel, done: done, read: read, write: write, oldStdout: old}
	t.Cleanup(func() {
		if run.finished {
			return
		}
		run.cancel()
		select {
		case <-run.done:
		case <-time.After(3 * time.Second):
		}
		_ = run.write.Close()
		os.Stdout = run.oldStdout
		_ = run.read.Close()
	})
	return run
}

func (r *runningSMSCommand) finish(t *testing.T) (string, error) {
	return r.complete(t, true)
}

func (r *runningSMSCommand) complete(t *testing.T, cancel bool) (string, error) {
	t.Helper()
	if r.finished {
		t.Fatal("command already finished")
	}
	if cancel {
		r.cancel()
	}
	err := r.wait(t)
	_ = r.write.Close()
	os.Stdout = r.oldStdout
	b, readErr := io.ReadAll(r.read)
	_ = r.read.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	r.finished = true
	return string(b), err
}

func (r *runningSMSCommand) wait(t *testing.T) error {
	t.Helper()
	if !r.doneConsumed {
		select {
		case r.result = <-r.done:
			r.doneConsumed = true
		case <-time.After(3 * time.Second):
			t.Fatal("SMS command did not stop and join its listener")
		}
	}
	return r.result
}

func waitFor(t *testing.T, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if predicate() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition timed out")
}

func assertPortReleased(t *testing.T, port string) {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		t.Fatalf("listener port %s not released: %v", port, err)
	}
	_ = ln.Close()
}

func TestBothSMSWebhookCommandsServeChallengeDuringRegistration(t *testing.T) {
	for _, name := range []string{"listen", "set-webhook"} {
		t.Run(name, func(t *testing.T) {
			port := freeLoopbackPort(t)
			callback := "http://127.0.0.1:" + port + "/"
			provider, server := newSMSProvider(t, "", false)
			defer server.Close()
			args := []string{"sms", "listen", "--webhook", callback, "--port", port}
			if name == "set-webhook" {
				args = []string{"sms", "set-webhook", callback, "--port", port}
			}
			cmd := startSMSCommand(t, server.URL, args...)
			waitFor(t, func() bool {
				u, enabled, _, challenged, gets := provider.snapshot()
				return u == callback && enabled && challenged && gets >= 2
			})
			stdout, err := cmd.finish(t)
			if err == nil || !errors.Is(err, context.Canceled) {
				t.Fatalf("cancel result = %v, want context canceled", err)
			}
			want := `{"event":"SMS","caller_id":"+15551230001","caller_did":"+18005550100","text":"synthetic + percent % 日本語"}` + "\n"
			if stdout != want {
				t.Fatalf("stdout=%q want only SMS event %q", stdout, want)
			}
			_, _, requests, challenged, _ := provider.snapshot()
			if !challenged {
				t.Fatal("provider challenge did not receive exact echo")
			}
			wantRequests := []string{"GET /v1/pbx/webhooks/", "POST /v1/pbx/webhooks/url/", "POST /v1/pbx/webhooks/hooks/", "GET /v1/pbx/webhooks/"}
			if fmt.Sprint(requests) != fmt.Sprint(wantRequests) {
				t.Fatalf("provider requests=%v want %v", requests, wantRequests)
			}
			assertPortReleased(t, port)
		})
	}
}

func TestSMSWebhookSkipsHookUpdateWhenAlreadyEnabled(t *testing.T) {
	port := freeLoopbackPort(t)
	callback := "http://127.0.0.1:" + port + "/"
	provider, server := newSMSProvider(t, callback, true)
	defer server.Close()
	cmd := startSMSCommand(t, server.URL, "sms", "set-webhook", callback, "--port", port)
	waitFor(t, func() bool {
		_, _, requests, challenged, _ := provider.snapshot()
		return challenged && len(requests) >= 3
	})
	stdout, _ := cmd.finish(t)
	if stdout == "" {
		t.Fatal("challenge test did not deliver an SMS")
	}
	_, _, requests, _, _ := provider.snapshot()
	for _, r := range requests {
		if r == "POST /v1/pbx/webhooks/hooks/" {
			t.Fatal("already-enabled SMS hook was posted again")
		}
	}
	assertPortReleased(t, port)
}

func TestExistingURLWithDisabledSMSIsActionableAndUnchanged(t *testing.T) {
	for _, command := range [][]string{{"sms", "listen", "--webhook"}, {"sms", "set-webhook"}} {
		t.Run(strings.Join(command, "-"), func(t *testing.T) {
			port := freeLoopbackPort(t)
			callback := "http://127.0.0.1:" + port + "/"
			provider, server := newSMSProvider(t, callback, false)
			defer server.Close()
			args := append(append([]string{}, command...), callback, "--port", port)
			if command[1] == "listen" {
				args = []string{"sms", "listen", "--webhook", callback, "--port", port}
			}
			cmd := startSMSCommand(t, server.URL, args...)
			waitFor(t, func() bool { _, _, requests, _, _ := provider.snapshot(); return len(requests) >= 1 })
			stdout, err := cmd.complete(t, false)
			if err == nil || !strings.Contains(err.Error(), "SMS hooks are disabled for this existing URL") {
				t.Fatalf("error=%v", err)
			}
			if stdout != "" {
				t.Fatalf("stdout on failure=%q", stdout)
			}
			_, enabled, requests, _, _ := provider.snapshot()
			if enabled || len(requests) != 1 {
				t.Fatalf("provider changed: enabled=%t requests=%v", enabled, requests)
			}
			assertPortReleased(t, port)
		})
	}
}

func TestListenWithoutURLRejectsDisabledConfiguredDestination(t *testing.T) {
	port := freeLoopbackPort(t)
	provider, server := newSMSProvider(t, "https://existing.synthetic/callback", false)
	defer server.Close()
	cmd := startSMSCommand(t, server.URL, "sms", "listen", "--port", port)
	stdout, err := cmd.complete(t, false)
	if err == nil || !strings.Contains(err.Error(), "SMS hooks are disabled for the configured URL") {
		t.Fatalf("error=%v", err)
	}
	if stdout != "" {
		t.Fatalf("stdout=%q", stdout)
	}
	_, _, requests, _, _ := provider.snapshot()
	if fmt.Sprint(requests) != fmt.Sprint([]string{"GET /v1/pbx/webhooks/"}) {
		t.Fatalf("unexpected provider operations: %v", requests)
	}
	assertPortReleased(t, port)
}

func TestSMSListenerRefusesSharedURLWithOtherEnabledConsumers(t *testing.T) {
	port := freeLoopbackPort(t)
	callback := "https://new.synthetic/callback"
	provider, server := newSMSProvider(t, "https://old.synthetic/callback", true)
	provider.otherHooks["call_tracking"] = true
	defer server.Close()
	cmd := startSMSCommand(t, server.URL, "sms", "listen", "--webhook", callback, "--port", port)
	stdout, err := cmd.complete(t, false)
	if err == nil || !strings.Contains(err.Error(), "call_tracking") {
		t.Fatalf("expected shared-hook refusal, got %v", err)
	}
	if stdout != "" {
		t.Fatalf("stdout=%q", stdout)
	}
	u, _, requests, _, _ := provider.snapshot()
	if u != "https://old.synthetic/callback" || fmt.Sprint(requests) != fmt.Sprint([]string{"GET /v1/pbx/webhooks/"}) {
		t.Fatalf("provider changed before refusal: url=%s requests=%v", u, requests)
	}
	assertPortReleased(t, port)
}

func TestWebhookManagementPreservesOtherHooksAndDeletesOnlySharedURL(t *testing.T) {
	provider, server := newSMSProvider(t, "https://old.synthetic/callback", true)
	provider.otherHooks["call_tracking"] = true
	provider.otherHooks["speech_recognition"] = false
	provider.skipEcho = true
	defer server.Close()
	cmd := startSMSCommand(t, server.URL, "sms", "webhook", "set-hook", "call_tracking", "disable")
	waitFor(t, func() bool { _, _, rs, _, _ := provider.snapshot(); return len(rs) >= 3 })
	_, err := cmd.complete(t, false)
	if err != nil {
		t.Fatal(err)
	}
	if provider.otherHooks["call_tracking"] {
		t.Fatal("selected hook was not disabled")
	}
	if !provider.enabled {
		t.Fatal("SMS hook was changed as a side effect")
	}
	cmd = startSMSCommand(t, server.URL, "sms", "webhook", "set-url", "https://new.synthetic/callback")
	waitFor(t, func() bool { _, _, rs, _, _ := provider.snapshot(); return len(rs) >= 6 })
	_, err = cmd.complete(t, false)
	if err != nil {
		t.Fatal(err)
	}
	if provider.url != "https://new.synthetic/callback" || !provider.enabled || provider.otherHooks["call_tracking"] {
		t.Fatalf("URL replacement altered unrelated flags: url=%q sms=%t hooks=%v", provider.url, provider.enabled, provider.otherHooks)
	}
	cmd = startSMSCommand(t, server.URL, "sms", "webhook", "clear")
	waitFor(t, func() bool { _, _, rs, _, _ := provider.snapshot(); return len(rs) >= 9 })
	_, err = cmd.complete(t, false)
	if err != nil {
		t.Fatal(err)
	}
	if provider.url != "" || !provider.enabled || provider.otherHooks["call_tracking"] {
		t.Fatalf("clear changed hook flags: url=%q sms=%t hooks=%v", provider.url, provider.enabled, provider.otherHooks)
	}
	_, _, requests, _, _ := provider.snapshot()
	if !containsString(requests, "DELETE /v1/pbx/webhooks/url/") {
		t.Fatalf("clear did not use provider DELETE: %v", requests)
	}
}

func TestListenAndSetWebhookPersistSMSForInboxAfterRestart(t *testing.T) {
	for _, mode := range []string{"listen", "set-webhook"} {
		t.Run(mode, func(t *testing.T) {
			port := freeLoopbackPort(t)
			callback := "http://127.0.0.1:" + port + "/"
			path := t.TempDir() + "/private/inbox.db"
			provider, server := newSMSProvider(t, "", false)
			defer server.Close()
			args := []string{"sms", "listen", "--webhook", callback, "--port", port, "--inbox-db", path, "--retention-days", "0"}
			if mode == "set-webhook" {
				args = []string{"sms", "set-webhook", callback, "--port", port, "--inbox-db", path, "--retention-days", "0"}
			}
			listener := startSMSCommand(t, server.URL, args...)
			waitFor(t, func() bool { _, _, _, challenged, _ := provider.snapshot(); return challenged })
			_, listenerErr := listener.finish(t)
			if !errors.Is(listenerErr, context.Canceled) {
				t.Fatalf("listener stop result=%v", listenerErr)
			}
			listOutput := executeLocalSMS(t, []string{"sms", "inbox", "list", "--db", path, "--limit", "10", "--output", "json"})
			var page struct {
				Messages []map[string]any `json:"messages"`
			}
			if err := json.Unmarshal(listOutput, &page); err != nil {
				t.Fatalf("list JSON %q: %v", listOutput, err)
			}
			if len(page.Messages) != 1 || page.Messages[0]["text"] != "synthetic + percent % 日本語" {
				t.Fatalf("stored message=%v", page.Messages)
			}
			id := fmt.Sprint(page.Messages[0]["id"])
			showOutput := executeLocalSMS(t, []string{"sms", "inbox", "show", id, "--db", path, "--output", "json"})
			var message map[string]any
			if err := json.Unmarshal(showOutput, &message); err != nil {
				t.Fatalf("show JSON %q: %v", showOutput, err)
			}
			if message["caller_id"] != "+15551230001" {
				t.Fatalf("shown message=%v", message)
			}
		})
	}
}

func executeLocalSMS(t *testing.T, args []string) []byte {
	t.Helper()
	root := &cobra.Command{Use: "zadarma-cli", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().String("output", "text", "")
	root.PersistentFlags().Bool("dry-run", false, "")
	root.AddCommand(NewSMSCmd(nil))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		t.Fatalf("command failed: %v", err)
	}
	return out.Bytes()
}

func TestWebhookSetURLDryRunExplainsAllSharedHooksWithoutCalls(t *testing.T) {
	provider, server := newSMSProvider(t, "https://old.synthetic/callback", true)
	defer server.Close()
	cmd := startSMSCommand(t, server.URL, "sms", "webhook", "set-url", "https://new.synthetic/callback", "--dry-run")
	stdout, err := cmd.complete(t, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "number_lookup") || !strings.Contains(stdout, "speech_recognition") || !strings.Contains(stdout, "unknown offline") {
		t.Fatalf("preview omitted shared hook effects: %s", stdout)
	}
	_, _, requests, _, _ := provider.snapshot()
	if len(requests) != 0 {
		t.Fatalf("dry-run called provider: %v", requests)
	}
}

func containsString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func TestWebhookPartialFailuresReportRegistrationAndReleasePort(t *testing.T) {
	for _, field := range []string{"failHooks", "failFinal"} {
		t.Run(field, func(t *testing.T) {
			port := freeLoopbackPort(t)
			callback := "http://127.0.0.1:" + port + "/"
			provider, server := newSMSProvider(t, "", false)
			if field == "failHooks" {
				provider.failHooks = true
			} else {
				provider.failFinal = true
			}
			defer server.Close()
			cmd := startSMSCommand(t, server.URL, "sms", "set-webhook", callback, "--port", port)
			waitFor(t, func() bool {
				u, _, requests, _, gets := provider.snapshot()
				if field == "failHooks" {
					return u == callback && len(requests) >= 3
				}
				return u == callback && gets >= 2
			})
			stdout, err := cmd.complete(t, false)
			if err == nil || !strings.Contains(err.Error(), "partial account change") && !strings.Contains(err.Error(), "webhook URL was registered") {
				t.Fatalf("error=%v", err)
			}
			wantSMS := `{"event":"SMS","caller_id":"+15551230001","caller_did":"+18005550100","text":"synthetic + percent % 日本語"}` + "\n"
			if stdout != wantSMS {
				t.Fatalf("stdout on failed setup is not the one accepted SMS event: %q", stdout)
			}
			assertPortReleased(t, port)
		})
	}
}

func TestBothSMSCommandsBindFailureMakesNoProviderCalls(t *testing.T) {
	for _, mode := range []string{"listen", "set-webhook"} {
		t.Run(mode, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = listener.Close() }()
			port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
			provider, server := newSMSProvider(t, "", false)
			defer server.Close()
			args := []string{"sms", "set-webhook", "https://synthetic.invalid/callback", "--port", port}
			if mode == "listen" {
				args = []string{"sms", "listen", "--webhook", "https://synthetic.invalid/callback", "--port", port}
			}
			cmd := startSMSCommand(t, server.URL, args...)
			stdout, err := cmd.complete(t, false)
			if err == nil || !strings.Contains(err.Error(), "cannot bind listener") {
				t.Fatalf("error=%v", err)
			}
			if stdout != "" {
				t.Fatalf("stdout=%q", stdout)
			}
			_, _, requests, _, _ := provider.snapshot()
			if len(requests) != 0 {
				t.Fatalf("provider calls on busy port: %v", requests)
			}
		})
	}
}

func TestSMSListenerCancellationDuringRegistrationAndEchoWait(t *testing.T) {
	for _, phase := range []string{"setup", "echo"} {
		t.Run(phase, func(t *testing.T) {
			port := freeLoopbackPort(t)
			callback := "http://127.0.0.1:" + port + "/"
			provider, server := newSMSProvider(t, "", false)
			if phase == "setup" {
				provider.blockRegistration = true
			} else {
				provider.skipEcho = true
			}
			defer server.Close()
			cmd := startSMSCommand(t, server.URL, "sms", "listen", "--webhook", callback, "--port", port)
			waitFor(t, func() bool {
				_, _, _, _, gets := provider.snapshot()
				if phase == "setup" {
					select {
					case <-provider.registered:
						return true
					default:
						return false
					}
				}
				return gets >= 2
			})
			stdout, err := cmd.finish(t)
			if err == nil || !errors.Is(err, context.Canceled) {
				t.Fatalf("cancel result=%v", err)
			}
			if stdout != "" {
				t.Fatalf("unexpected stdout: %q", stdout)
			}
			assertPortReleased(t, port)
		})
	}
}
