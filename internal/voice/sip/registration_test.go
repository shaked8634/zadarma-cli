package sip

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/icholy/digest"
)

type mockRegistrar struct {
	ua                   *sipgo.UserAgent
	server               *sipgo.Server
	conn                 *net.UDPConn
	done                 chan error
	mu                   sync.Mutex
	requests, authorized int
	expiries             []int
	user, password       string
}

func startMockRegistrar(t *testing.T, user, password string) *mockRegistrar {
	t.Helper()
	ua, err := sipgo.NewUA(sipgo.WithUserAgent("local-mock-registrar"))
	if err != nil {
		t.Fatal(err)
	}
	server, err := sipgo.NewServer(ua)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	m := &mockRegistrar{ua: ua, server: server, conn: conn, done: make(chan error, 1), user: user, password: password}
	server.OnRegister(func(req *sip.Request, tx sip.ServerTransaction) {
		m.mu.Lock()
		m.requests++
		m.mu.Unlock()
		header := req.GetHeader("Authorization")
		if header == nil {
			challenge := &digest.Challenge{Realm: "local-test", Nonce: "synthetic-nonce", Opaque: "fixture", Algorithm: "MD5"}
			response := sip.NewResponseFromRequest(req, sip.StatusUnauthorized, "Unauthorized", nil)
			response.AppendHeader(sip.NewHeader("WWW-Authenticate", challenge.String()))
			_ = tx.Respond(response)
			return
		}
		credentials, parseErr := digest.ParseCredentials(header.Value())
		if parseErr != nil || credentials.Username != m.user {
			_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusForbidden, "Forbidden", nil))
			return
		}
		challenge := &digest.Challenge{Realm: "local-test", Nonce: "synthetic-nonce", Opaque: "fixture", Algorithm: "MD5"}
		expected, digestErr := digest.Digest(challenge, digest.Options{Method: "REGISTER", URI: credentials.URI, Username: credentials.Username, Password: m.password})
		if digestErr != nil || expected.Response != credentials.Response {
			_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusForbidden, "Forbidden", nil))
			return
		}
		expiry := 0
		if h := req.GetHeader("Expires"); h != nil {
			expiry, _ = strconv.Atoi(h.Value())
		}
		m.mu.Lock()
		m.authorized++
		m.expiries = append(m.expiries, expiry)
		m.mu.Unlock()
		res := sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil)
		res.AppendHeader(sip.NewHeader("Expires", fmt.Sprint(expiry)))
		_ = tx.Respond(res)
	})
	go func() { m.done <- server.ServeUDP(conn) }()
	return m
}

func (m *mockRegistrar) close() { _ = m.conn.Close(); _ = m.ua.Close(); <-m.done }
func (m *mockRegistrar) stats() (int, int, []int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.requests, m.authorized, append([]int(nil), m.expiries...)
}

func TestRegistrarDigestRefreshAndUnregister(t *testing.T) {
	const username, password = "extension-1", "synthetic-password"
	mock := startMockRegistrar(t, username, password)
	defer mock.close()
	client, err := NewRegistrarClient(RegistrarConfig{Address: mock.conn.LocalAddr().(*net.UDPAddr), Username: username, Password: password, ContactHost: "127.0.0.1", ContactPort: 5099})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	expiry, err := client.Register(ctx, time.Second)
	if err != nil || expiry != time.Second {
		t.Fatalf("expiry=%s err=%v", expiry, err)
	}
	if err := client.Unregister(ctx); err != nil {
		t.Fatal(err)
	}
	requests, authorized, expiries := mock.stats()
	if requests != 4 || authorized != 2 || len(expiries) != 2 || expiries[0] != 1 || expiries[1] != 0 {
		t.Fatalf("requests=%d authenticated=%d expiries=%v", requests, authorized, expiries)
	}
}

func TestRegistrarKeepRegisteredRefreshesMockRegistrar(t *testing.T) {
	registrar := startMockRegistrar(t, "extension-1", "synthetic-password")
	defer registrar.close()
	client, err := NewRegistrarClient(RegistrarConfig{
		Address: registrar.conn.LocalAddr().(*net.UDPAddr), Username: "extension-1",
		Password: "synthetic-password", ContactHost: "127.0.0.1", ContactPort: 5060,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	done := make(chan error, 1)
	go func() {
		done <- KeepRegistered(ctx, client, RegistrationPolicy{
			Expires: time.Second, RefreshBefore: 750 * time.Millisecond,
			RetryMin: 10 * time.Millisecond, RetryMax: 20 * time.Millisecond,
			UnregisterTimeout: time.Second,
		})
	}()
	<-ctx.Done()
	cancel()
	if err := <-done; err != nil && err != context.Canceled && err != context.DeadlineExceeded {
		t.Fatal(err)
	}
	requests, authorized, expiries := registrar.stats()
	if requests < 6 || authorized < 3 || expiries[len(expiries)-1] != 0 {
		t.Fatalf("REGISTER refresh/unregister sequence requests=%d authorized=%d expiries=%v", requests, authorized, expiries)
	}
}

func TestRegistrarRejectsWrongDigestPassword(t *testing.T) {
	mock := startMockRegistrar(t, "extension-1", "right-password")
	defer mock.close()
	client, err := NewRegistrarClient(RegistrarConfig{Address: mock.conn.LocalAddr().(*net.UDPAddr), Username: "extension-1", Password: "wrong-password", ContactHost: "127.0.0.1", ContactPort: 5099})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := client.Register(ctx, time.Second); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("expected failed authentication, got %v", err)
	}
}

type retryRegistrar struct {
	mu                              sync.Mutex
	attempts, unregisters, failures int
	called                          chan time.Time
}

func (r *retryRegistrar) Register(ctx context.Context, d time.Duration) (time.Duration, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attempts++
	if r.called != nil {
		select {
		case r.called <- time.Now():
		default:
		}
	}
	if r.failures > 0 {
		r.failures--
		return 0, fmt.Errorf("synthetic transient failure")
	}
	return d, nil
}
func (r *retryRegistrar) Unregister(context.Context) error {
	r.mu.Lock()
	r.unregisters++
	r.mu.Unlock()
	return nil
}

func TestKeepRegisteredRenewsBeforeExpiryAndUnregisters(t *testing.T) {
	r := &retryRegistrar{called: make(chan time.Time, 8)}
	var events []RegistrationEvent
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- KeepRegistered(ctx, r, RegistrationPolicy{Expires: 300 * time.Millisecond, RefreshBefore: 200 * time.Millisecond, RetryMin: 10 * time.Millisecond, RetryMax: 30 * time.Millisecond, OnEvent: func(e RegistrationEvent) { events = append(events, e) }})
	}()
	first := <-r.called
	second := <-r.called
	delta := second.Sub(first)
	if delta > 150*time.Millisecond {
		t.Fatalf("registration refresh after %s, wanted before 150ms", delta)
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatalf("KeepRegistered err=%v", err)
	}
	r.mu.Lock()
	attempts, unregisters := r.attempts, r.unregisters
	r.mu.Unlock()
	if attempts < 2 || unregisters != 1 {
		t.Fatalf("attempts=%d unregisters=%d", attempts, unregisters)
	}
	if len(events) < 3 || events[0].State != "registered" || events[len(events)-1].State != "unregistered" || events[0].Type != "registration" {
		t.Fatalf("registration health events=%+v", events)
	}
}

func TestKeepRegisteredUsesCappedBackoff(t *testing.T) {
	r := &retryRegistrar{failures: 100}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- KeepRegistered(ctx, r, RegistrationPolicy{Expires: time.Second, RetryMin: 10 * time.Millisecond, RetryMax: 20 * time.Millisecond})
	}()
	time.Sleep(95 * time.Millisecond)
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatalf("KeepRegistered err=%v", err)
	}
	r.mu.Lock()
	attempts, unregisters := r.attempts, r.unregisters
	r.mu.Unlock()
	if attempts < 5 || attempts > 9 || unregisters != 0 {
		t.Fatalf("attempts=%d unregisters=%d", attempts, unregisters)
	}
}
