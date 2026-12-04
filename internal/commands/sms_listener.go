package commands

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/zadarma/zadarma-cli/internal/client"
	"github.com/zadarma/zadarma-cli/internal/inbox"
)

const maxSMSWebhookBody = 1 << 20
const smsEchoTimeout = 60 * time.Second

// SMSClient is the API surface used by the SMS commands.
type SMSClient interface {
	SendSMS(string, string, string) (map[string]interface{}, error)
	SendSMSWithLanguage(string, string, string, string) (map[string]interface{}, error)
	GetSMSTemplates(string, int, int) (map[string]interface{}, error)
	GetSMSSenders(string) ([]map[string]interface{}, error)
	GetWebhooks() (map[string]interface{}, error)
	SetWebhook(string) (map[string]interface{}, error)
	SetWebhookHooks(bool) (map[string]interface{}, error)
	SetWebhookHook(string, bool) (map[string]interface{}, error)
	DeleteWebhook() (map[string]interface{}, error)
	WebhookSecret() string
}

type SMSInbox interface {
	Append(context.Context, inbox.Message) (inbox.Message, error)
}

type SMSClientFactory func(context.Context) SMSClient

func smsSignature(secret, result string) string {
	sum := hmac.New(sha1.New, []byte(secret))
	_, _ = sum.Write([]byte(result))
	return base64.StdEncoding.EncodeToString([]byte(hex.EncodeToString(sum.Sum(nil))))
}

func newSMSHandler(secret string, jsonOutput bool, accept func(string), echoes chan<- string) http.Handler {
	return newSMSHandlerWithInbox(secret, jsonOutput, accept, echoes, nil)
}

func newSMSHandlerWithInbox(secret string, jsonOutput bool, accept func(string), echoes chan<- string, store SMSInbox) http.Handler {
	return newEventHandler(secret, jsonOutput, accept, echoes, store, false)
}

// IncomingEvent is a signed non-SMS webhook event passed through unchanged.
type IncomingEvent struct {
	Event  string          `json:"event"`
	Result json.RawMessage `json:"result"`
}

// newEventHandler serves the shared webhook. With acceptOther, signed non-SMS
// events are emitted as IncomingEvent lines instead of being rejected.
func newEventHandler(secret string, jsonOutput bool, accept func(string), echoes chan<- string, store SMSInbox, acceptOther bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if echo, ok := r.URL.Query()["zd_echo"]; ok && len(echo) > 0 {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				_, _ = io.WriteString(w, echo[0])
				if echoes != nil {
					select {
					case echoes <- echo[0]:
					default:
					}
				}
				return
			}
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		defer func() { _ = r.Body.Close() }()
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxSMSWebhookBody))
		if err != nil {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		form, err := url.ParseQuery(string(body))
		if err != nil {
			http.Error(w, "invalid form", http.StatusBadRequest)
			return
		}
		result := form["result"]
		if len(result) != 1 {
			http.Error(w, "missing result", http.StatusBadRequest)
			return
		}
		got, err := base64.StdEncoding.DecodeString(r.Header.Get("Signature"))
		want, _ := base64.StdEncoding.DecodeString(smsSignature(secret, result[0]))
		if err != nil || len(got) != len(want) || !hmac.Equal(got, want) {
			http.Error(w, "invalid signature", http.StatusUnauthorized)
			return
		}
		if event := form.Get("event"); event != "SMS" && acceptOther {
			if event == "" || !json.Valid([]byte(result[0])) {
				http.Error(w, "invalid event", http.StatusBadRequest)
				return
			}
			if accept != nil {
				if jsonOutput {
					line, _ := json.Marshal(IncomingEvent{Event: event, Result: json.RawMessage(result[0])})
					accept(string(line))
				} else {
					accept(fmt.Sprintf("INCOMING EVENT %s result=%s", event, result[0]))
				}
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		if form.Get("event") != "SMS" {
			http.Error(w, "event type has no consumer at this endpoint", http.StatusNotImplemented)
			return
		}
		var sms IncomingSMS
		if err := json.Unmarshal([]byte(result[0]), &sms); err != nil {
			http.Error(w, "invalid SMS result", http.StatusBadRequest)
			return
		}
		sms.Event = "SMS"
		if store != nil {
			if _, err := store.Append(r.Context(), inbox.Message{Event: sms.Event, CallerID: sms.CallerID, CallerDID: sms.CallerDid, Text: sms.Text, Timestamp: sms.Timestamp, ReceivedAt: time.Now().UTC()}); err != nil {
				http.Error(w, "SMS could not be committed to the local inbox", http.StatusInternalServerError)
				return
			}
		}
		if jsonOutput {
			line, _ := json.Marshal(sms)
			if accept != nil {
				accept(string(line))
			}
		} else if accept != nil {
			accept(fmt.Sprintf("INCOMING SMS from=%q to=%q text=%q", sms.CallerID, sms.CallerDid, sms.Text))
		}
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

func webhookSMSState(info map[string]interface{}) (string, bool) {
	urlValue, _ := info["url"].(string)
	hooks, _ := info["hooks"].(map[string]interface{})
	v := hooks["sms"]
	return urlValue, v == true || fmt.Sprint(v) == "true"
}

var webhookEventNames = []string{"number_lookup", "call_tracking", "sms", "speech_recognition"}

func webhookEnabled(info map[string]interface{}, name string) bool {
	hooks, _ := info["hooks"].(map[string]interface{})
	v := hooks[name]
	return v == true || strings.EqualFold(fmt.Sprint(v), "true")
}

func webhookOtherEnabled(info map[string]interface{}) []string {
	var enabled []string
	for _, name := range webhookEventNames {
		if name != "sms" && webhookEnabled(info, name) {
			enabled = append(enabled, name)
		}
	}
	return enabled
}

func configureSMSWebhook(c SMSClient, target string) error {
	return configureSharedWebhook(c, target, false)
}

func configureSharedWebhook(c SMSClient, target string, acceptOther bool) error {
	previous, err := c.GetWebhooks()
	if err != nil {
		return fmt.Errorf("failed to read previous webhook settings: %w", err)
	}
	previousURL, smsEnabled := webhookSMSState(previous)
	other := webhookOtherEnabled(previous)
	if len(other) > 0 && !acceptOther {
		return client.ProviderErrorf("cannot redirect the shared webhook while other hooks are enabled (%s); route those events to their existing consumer or disable them first", strings.Join(other, ", "))
	}
	if previousURL == target && !smsEnabled {
		return client.ProviderErrorf("SMS hooks are disabled for this existing URL; enable SMS hooks in Zadarma account settings before listening")
	}
	if _, err := c.SetWebhook(target); err != nil {
		return err
	}
	if !smsEnabled {
		if _, err := c.SetWebhookHooks(true); err != nil {
			return fmt.Errorf("webhook URL was registered, but enabling SMS hooks failed; partial account change: %w", err)
		}
	}
	final, err := c.GetWebhooks()
	if err != nil {
		return fmt.Errorf("webhook URL was registered, but final verification failed; partial account change: %w", err)
	}
	finalURL, finalEnabled := webhookSMSState(final)
	if finalURL != target || !finalEnabled {
		return client.ProviderErrorf("webhook URL was registered, but final verification failed (SMS enabled: %t); check account settings", finalEnabled)
	}
	return nil
}

// runSMSListener binds and serves before touching provider settings, and owns
// the complete listener, configuration, echo, and cancellation lifecycle.
func runSMSListenerWithInbox(ctx context.Context, port, target string, c SMSClient, jsonOutput bool, echoTimeout time.Duration, store SMSInbox) error {
	return runWebhookListener(ctx, port, target, c, jsonOutput, echoTimeout, store, false)
}

func runWebhookListener(ctx context.Context, port, target string, c SMSClient, jsonOutput bool, echoTimeout time.Duration, store SMSInbox, acceptOther bool) error {
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return client.WrapError(client.ErrorRuntime, fmt.Errorf("cannot bind listener: %w", err))
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var outputMu sync.Mutex
	emit := func(line string) { outputMu.Lock(); defer outputMu.Unlock(); _, _ = fmt.Fprintln(os.Stdout, line) }
	echoes := make(chan string, 1)
	server := &http.Server{Handler: newEventHandler(c.WebhookSecret(), jsonOutput, emit, echoes, store, acceptOther), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second}
	serveDone := make(chan struct{})
	serveErrors := make(chan error, 1)
	go func() {
		defer close(serveDone)
		err := server.Serve(listener)
		if err != nil && err != http.ErrServerClosed {
			serveErrors <- err
			cancel()
		}
	}()
	defer func() {
		shutdownCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
		}
		_ = listener.Close()
		<-serveDone
	}()
	if err := waitForSMSServer(ctx, listener); err != nil {
		return client.WrapError(client.ErrorRuntime, fmt.Errorf("SMS listener failed to become ready: %w", err))
	}

	if target == "" {
		settings, err := c.GetWebhooks()
		if err != nil {
			return err
		}
		currentURL, enabled := webhookSMSState(settings)
		other := webhookOtherEnabled(settings)
		if len(other) > 0 && !acceptOther {
			return client.ProviderErrorf("cannot use the shared webhook while other hooks are enabled (%s); route those events to their existing consumer or disable them first", strings.Join(other, ", "))
		}
		if currentURL == "" {
			return client.ProviderErrorf("no webhook URL configured; run 'zadarma-cli sms set-webhook <URL>' first")
		}
		if !enabled {
			return client.ProviderErrorf("SMS hooks are disabled for the configured URL; enable SMS hooks in Zadarma account settings before listening")
		}
	} else {
		if err := configureSharedWebhook(c, target, acceptOther); err != nil {
			return err
		}
		if err := awaitSMSChallenge(ctx, echoes, serveErrors, echoTimeout); err != nil {
			return err
		}
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-serveErrors:
		return client.WrapError(client.ErrorRuntime, err)
	}
}

func waitForSMSServer(ctx context.Context, listener net.Listener) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+listener.Addr().String()+"/", nil)
	if err != nil {
		return err
	}
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport, Timeout: 2 * time.Second}).Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusMethodNotAllowed {
		return fmt.Errorf("unexpected readiness status %d", response.StatusCode)
	}
	return nil
}

func awaitSMSChallenge(ctx context.Context, echoes <-chan string, serveErrors <-chan error, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-echoes:
		return nil
	case err := <-serveErrors:
		return client.WrapError(client.ErrorRuntime, err)
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return client.WrapError(client.ErrorRuntime, fmt.Errorf("validation timed out waiting for Zadarma zd_echo"))
	}
}
