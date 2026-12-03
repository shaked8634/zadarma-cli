package sip

import (
	"context"
	"errors"
	"math"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/icholy/digest"
	"github.com/zadarma/zadarma-cli/internal/voice"
	"github.com/zadarma/zadarma-cli/internal/voice/media"
	"github.com/zadarma/zadarma-cli/internal/voice/scripted"
)

type calleeMode int

const (
	calleeAnswer calleeMode = iota
	calleeReject
	calleeBusy
	calleeNoAnswer
	calleeLateAnswer
	calleeRemoteBye
)

type mockCallee struct {
	ua            *sipgo.UserAgent
	client        *sipgo.Client
	server        *sipgo.Server
	dialogs       *sipgo.DialogServerCache
	conn          *net.UDPConn
	done          chan error
	mode          calleeMode
	mu            sync.Mutex
	invites       int
	authorized    int
	cancels       int
	destinations  []string
	callerSIPPort int
	callerRTPPort int
	byeSeen       chan struct{}
	byeOnce       sync.Once
	answerAudio   chan error
}

func newMockCallee(t *testing.T, mode calleeMode) *mockCallee {
	t.Helper()
	ua, err := sipgo.NewUA(sipgo.WithUserAgent("loopback-callee"))
	if err != nil {
		t.Fatal(err)
	}
	client, err := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"))
	if err != nil {
		_ = ua.Close()
		t.Fatal(err)
	}
	server, err := sipgo.NewServer(ua)
	if err != nil {
		_ = ua.Close()
		t.Fatal(err)
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		_ = ua.Close()
		t.Fatal(err)
	}
	c := &mockCallee{ua: ua, client: client, server: server, conn: conn, done: make(chan error, 1), mode: mode, answerAudio: make(chan error, 1), byeSeen: make(chan struct{})}
	contact := sip.ContactHeader{Address: sip.Uri{Scheme: "sip", User: "controlled-callee", Host: "127.0.0.1", Port: conn.LocalAddr().(*net.UDPAddr).Port}}
	c.dialogs = sipgo.NewDialogServerCache(client, contact)
	server.OnInvite(c.handleInvite)
	server.OnAck(func(req *sip.Request, tx sip.ServerTransaction) { _ = c.dialogs.ReadAck(req, tx) })
	server.OnBye(func(req *sip.Request, tx sip.ServerTransaction) {
		if err := c.dialogs.ReadBye(req, tx); err != nil {
			_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusCallTransactionDoesNotExists, "Dialog missing", nil))
		}
		c.byeOnce.Do(func() { close(c.byeSeen) })
	})
	go func() { c.done <- server.ServeUDP(conn) }()
	return c
}

func (c *mockCallee) handleInvite(req *sip.Request, tx sip.ServerTransaction) {
	c.mu.Lock()
	c.invites++
	c.destinations = append(c.destinations, req.Recipient.User)
	if contact := req.Contact(); contact != nil {
		c.callerSIPPort = contact.Address.Port
	}
	c.mu.Unlock()
	if c.mode == calleeLateAnswer {
		time.Sleep(120 * time.Millisecond)
		c.answer(req, tx)
		return
	}
	challenge := &digest.Challenge{Realm: "loopback", Nonce: "synthetic-nonce", Opaque: "fixture", Algorithm: "MD5"}
	name := "Proxy-Authorization"
	if req.GetHeader(name) == nil {
		res := sip.NewResponseFromRequest(req, sip.StatusProxyAuthRequired, "Proxy Authentication Required", nil)
		res.AppendHeader(sip.NewHeader("Proxy-Authenticate", challenge.String()))
		_ = tx.Respond(res)
		return
	}
	credentials, parseErr := digest.ParseCredentials(req.GetHeader(name).Value())
	expected, digestErr := digest.Digest(challenge, digest.Options{Method: "INVITE", URI: req.Recipient.Addr(), Username: "test-extension", Password: "synthetic-password"})
	if parseErr != nil || digestErr != nil || credentials.Username != "test-extension" || credentials.Response != expected.Response {
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusForbidden, "Forbidden", nil))
		return
	}
	c.mu.Lock()
	c.authorized++
	c.mu.Unlock()
	if c.mode == calleeReject || c.mode == calleeBusy {
		status, reason := sip.StatusForbidden, "Rejected"
		if c.mode == calleeBusy {
			status, reason = sip.StatusBusyHere, "Busy"
		}
		_ = tx.Respond(sip.NewResponseFromRequest(req, status, reason, nil))
		return
	}
	dialog, err := c.dialogs.ReadInvite(req, tx)
	if err != nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusBadRequest, "Bad Dialog", nil))
		return
	}
	if err = dialog.Respond(sip.StatusRinging, "Ringing", nil); err != nil {
		return
	}
	if c.mode == calleeNoAnswer {
		<-dialog.Context().Done()
		c.mu.Lock()
		c.cancels++
		c.mu.Unlock()
		return
	}
	negotiated, err := media.NegotiateSDP(req.Body(), media.SupportedCodecs())
	if err != nil {
		_ = dialog.Respond(sip.StatusNotAcceptableHere, "Unsupported Media", nil)
		return
	}
	c.mu.Lock()
	c.callerRTPPort = negotiated.RemoteAddr.Port
	c.mu.Unlock()
	m, err := media.NewSession(media.Config{BindAddress: &net.UDPAddr{IP: net.ParseIP("127.0.0.1")}, Codec: negotiated.Codec})
	if err != nil {
		_ = dialog.Respond(sip.StatusInternalServerError, "Media Error", nil)
		return
	}
	defer func() { _ = m.Close() }()
	if err = m.SetRemote(negotiated.RemoteAddr); err != nil {
		return
	}
	answer, err := media.BuildSDP(media.SDPConfig{BindAddress: m.LocalAddr(), AdvertisedIP: net.ParseIP("127.0.0.1"), MediaPort: m.LocalAddr().Port, Codecs: []media.Codec{negotiated.Codec}})
	if err != nil {
		return
	}
	if err = dialog.RespondSDP(answer); err != nil {
		return
	}
	if c.mode == calleeRemoteBye {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		err = dialog.Bye(ctx)
		cancel()
		c.answerAudio <- err
		return
	}
	if c.mode == calleeAnswer {
		c.answerAudio <- runCalleeAudio(m)
	}
}

func (c *mockCallee) answer(req *sip.Request, tx sip.ServerTransaction) {
	dialog, err := c.dialogs.ReadInvite(req, tx)
	if err != nil {
		return
	}
	negotiated, err := media.NegotiateSDP(req.Body(), media.SupportedCodecs())
	if err != nil {
		return
	}
	m, err := media.NewSession(media.Config{BindAddress: &net.UDPAddr{IP: net.ParseIP("127.0.0.1")}, Codec: negotiated.Codec})
	if err != nil {
		return
	}
	defer func() { _ = m.Close() }()
	_ = m.SetRemote(negotiated.RemoteAddr)
	answer, err := media.BuildSDP(media.SDPConfig{BindAddress: m.LocalAddr(), AdvertisedIP: net.ParseIP("127.0.0.1"), MediaPort: m.LocalAddr().Port, Codecs: []media.Codec{negotiated.Codec}})
	if err != nil {
		return
	}
	_ = dialog.RespondSDP(answer)
}

func runCalleeAudio(m *media.Session) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	greeting := make([]voice.Frame, 0, 3)
	for len(greeting) < 3 {
		frame, err := m.Receive(ctx)
		if err != nil {
			return err
		}
		greeting = append(greeting, frame)
	}
	for i := 0; i < 5; i++ {
		if err := m.Send(ctx, tone(440, i)); err != nil {
			return err
		}
	}
	for i := 0; i < 2; i++ {
		if err := m.Send(ctx, voice.Frame{}); err != nil {
			return err
		}
	}
	echo := make([]voice.Frame, 0, 7)
	for len(echo) < 7 {
		frame, err := m.Receive(ctx)
		if err != nil {
			return err
		}
		echo = append(echo, frame)
	}
	if math.Abs(estimateHz(greeting)-880) > 120 || math.Abs(estimateHz(echo[:5])-440) > 80 {
		return errors.New("two-way audio tone mismatch")
	}
	if m.Stats().SentPackets != 7 || m.Stats().ReceivedPackets != 10 {
		return errors.New("unexpected RTP packet totals")
	}
	return nil
}

func (c *mockCallee) close() { _ = c.conn.Close(); _ = c.ua.Close(); <-c.done }

func TestNormalizeDestination(t *testing.T) {
	for raw, expected := range map[string]string{"+1 (415) 555-0123": "+14155550123", "00442071234567": "+442071234567", "14155550123": "+14155550123"} {
		actual, err := NormalizeDestination(raw)
		if err != nil || actual != expected {
			t.Fatalf("NormalizeDestination(%q) = %q, %v", raw, actual, err)
		}
	}
	for _, raw := range []string{"", "+1 23", "12345678#", "12345678?x", "abc12345678", "1234567890123456"} {
		if _, err := NormalizeDestination(raw); err == nil {
			t.Fatalf("expected invalid destination %q", raw)
		}
	}
}

func TestOutboundDigestTwoWayAudioAndCleanup(t *testing.T) {
	callee := newMockCallee(t, calleeAnswer)
	defer callee.close()
	var events []DialEvent
	err := Dial(context.Background(), DialConfig{Server: callee.conn.LocalAddr().(*net.UDPAddr), Identity: "test-extension", Password: "synthetic-password", Destination: "1 (415) 555-0123", AdvertiseIP: net.ParseIP("127.0.0.1"), MediaBindIP: net.ParseIP("127.0.0.1"), Deadline: 3 * time.Second, Script: scripted.Config{Greeting: makeToneFrames(880, 3), MaxFrames: 32, SilenceFrames: 2, SilenceThreshold: 500, IdleTimeout: time.Second}, OnEvent: func(event DialEvent) { events = append(events, event) }})
	if err != nil {
		t.Fatal(err)
	}
	callee.mu.Lock()
	invites, authorized := callee.invites, callee.authorized
	destinations := append([]string(nil), callee.destinations...)
	callee.mu.Unlock()
	if invites != 2 || authorized != 1 || len(destinations) != 2 || destinations[0] != "+14155550123" || destinations[1] != "+14155550123" {
		t.Fatalf("mock callee INVITEs=%d authorized=%d destinations=%v", invites, authorized, destinations)
	}
	select {
	case err := <-callee.answerAudio:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("callee did not finish two-way audio")
	}
	if len(events) != 4 || events[0].State != "dialing" || events[1].State != "ringing" || events[2].State != "answered" || events[3].Outcome != "completed" || events[3].Type != "terminal" {
		t.Fatalf("events=%+v", events)
	}
	terminalCount := 0
	for _, event := range events {
		if event.Type == "terminal" {
			terminalCount++
		}
	}
	if terminalCount != 1 {
		t.Fatalf("terminal event count=%d events=%+v", terminalCount, events)
	}
	callee.mu.Lock()
	sipPort, rtpPort := callee.callerSIPPort, callee.callerRTPPort
	callee.mu.Unlock()
	for _, port := range []int{sipPort, rtpPort} {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: port})
		if err != nil {
			t.Fatalf("outbound UDP port %d was not released: %v", port, err)
		}
		_ = conn.Close()
	}
	select {
	case <-callee.byeSeen:
	case <-time.After(time.Second):
		t.Fatal("callee did not receive caller BYE")
	}
}

func TestOutboundConversationSyntheticCalleeAudio(t *testing.T) {
	callee := newMockCallee(t, calleeAnswer)
	defer callee.close()
	engine, err := testConversationEngine("greeting outbound")
	if err != nil {
		t.Fatal(err)
	}
	var events []DialEvent
	err = Dial(context.Background(), DialConfig{Server: callee.conn.LocalAddr().(*net.UDPAddr), Identity: "test-extension", Password: "synthetic-password", Destination: "+14155550123", AdvertiseIP: net.ParseIP("127.0.0.1"), MediaBindIP: net.ParseIP("127.0.0.1"), Deadline: 3 * time.Second, Conversation: engine, OnEvent: func(e DialEvent) { events = append(events, e) }})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-callee.answerAudio:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("synthetic callee did not complete conversation audio")
	}
	if len(events) < 4 || events[len(events)-1].Type != "terminal" || events[len(events)-1].Outcome != "media_timeout" || events[len(events)-1].LocalCallID == "" || events[len(events)-1].Media.SentPackets == 0 || events[len(events)-1].Media.ReceivedPackets == 0 {
		t.Fatalf("conversation dial events=%+v", events)
	}
}

func TestOutboundDistinguishesBusyAndRejected(t *testing.T) {
	for _, test := range []struct {
		name    string
		mode    calleeMode
		outcome string
	}{
		{"busy", calleeBusy, "busy"}, {"rejected", calleeReject, "rejected"},
	} {
		t.Run(test.name, func(t *testing.T) {
			callee := newMockCallee(t, test.mode)
			defer callee.close()
			var events []DialEvent
			err := Dial(context.Background(), DialConfig{Server: callee.conn.LocalAddr().(*net.UDPAddr), Identity: "test-extension", Password: "synthetic-password", Destination: "+14155550123", AdvertiseIP: net.ParseIP("127.0.0.1"), MediaBindIP: net.ParseIP("127.0.0.1"), Deadline: time.Second, Script: scripted.Config{Greeting: makeToneFrames(880, 1)}, OnEvent: func(event DialEvent) { events = append(events, event) }})
			if err != nil {
				t.Fatal(err)
			}
			if len(events) == 0 || events[len(events)-1].Outcome != test.outcome || events[len(events)-1].Type != "terminal" {
				t.Fatalf("events=%+v", events)
			}
		})
	}
}

func TestOutboundCancellationAndNoAnswerTimeout(t *testing.T) {
	t.Run("early caller cancellation sends CANCEL", func(t *testing.T) {
		callee := newMockCallee(t, calleeNoAnswer)
		defer callee.close()
		ctx, cancel := context.WithCancel(context.Background())
		events := make(chan DialEvent, 8)
		done := make(chan error, 1)
		go func() {
			done <- Dial(ctx, DialConfig{Server: callee.conn.LocalAddr().(*net.UDPAddr), Identity: "test-extension", Password: "synthetic-password", Destination: "+14155550123", AdvertiseIP: net.ParseIP("127.0.0.1"), MediaBindIP: net.ParseIP("127.0.0.1"), Deadline: time.Second, Script: scripted.Config{Greeting: makeToneFrames(880, 1)}, OnEvent: func(event DialEvent) { events <- event }})
		}()
		for {
			select {
			case event := <-events:
				if event.State == "ringing" {
					cancel()
					goto canceled
				}
			case <-time.After(time.Second):
				t.Fatal("callee never rang")
			}
		}
	canceled:
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		cancel()
		var terminal *DialEvent
		for len(events) > 0 {
			event := <-events
			if event.Type == "terminal" {
				terminal = &event
			}
		}
		if terminal == nil || terminal.Outcome != "cancelled" {
			t.Fatalf("terminal=%+v", terminal)
		}
		callee.mu.Lock()
		cancels := callee.cancels
		callee.mu.Unlock()
		if cancels != 1 {
			t.Fatalf("callee CANCEL callbacks=%d", cancels)
		}
	})
	t.Run("ring deadline returns no answer", func(t *testing.T) {
		callee := newMockCallee(t, calleeNoAnswer)
		defer callee.close()
		var events []DialEvent
		started := time.Now()
		err := Dial(context.Background(), DialConfig{Server: callee.conn.LocalAddr().(*net.UDPAddr), Identity: "test-extension", Password: "synthetic-password", Destination: "+14155550123", AdvertiseIP: net.ParseIP("127.0.0.1"), MediaBindIP: net.ParseIP("127.0.0.1"), Deadline: 120 * time.Millisecond, Script: scripted.Config{Greeting: makeToneFrames(880, 1)}, OnEvent: func(event DialEvent) { events = append(events, event) }})
		if err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(started); elapsed > time.Second {
			t.Fatalf("deadline cleanup took %v", elapsed)
		}
		if len(events) == 0 || events[len(events)-1].Outcome != "no_answer" {
			t.Fatalf("events=%+v", events)
		}
		callee.mu.Lock()
		cancels := callee.cancels
		callee.mu.Unlock()
		if cancels != 1 {
			t.Fatalf("callee CANCEL callbacks=%d", cancels)
		}
	})
}

func TestOutboundLateAnswerIsAcknowledgedAndHungUp(t *testing.T) {
	callee := newMockCallee(t, calleeLateAnswer)
	defer callee.close()
	var events []DialEvent
	err := Dial(context.Background(), DialConfig{Server: callee.conn.LocalAddr().(*net.UDPAddr), Identity: "test-extension", Password: "synthetic-password", Destination: "+14155550123", AdvertiseIP: net.ParseIP("127.0.0.1"), MediaBindIP: net.ParseIP("127.0.0.1"), Deadline: 70 * time.Millisecond, Script: scripted.Config{Greeting: makeToneFrames(880, 1)}, OnEvent: func(event DialEvent) { events = append(events, event) }})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 || events[len(events)-1].Outcome != "no_answer" || !events[len(events)-1].LateAnswer || !events[len(events)-1].CleanupOK {
		t.Fatalf("late-answer events=%+v", events)
	}
	select {
	case <-callee.byeSeen:
	case <-time.After(time.Second):
		t.Fatal("late answer was not BYE-cleaned")
	}
}

func TestOutboundRemoteHangupEndsScriptAndClosesMedia(t *testing.T) {
	callee := newMockCallee(t, calleeRemoteBye)
	defer callee.close()
	var events []DialEvent
	err := Dial(context.Background(), DialConfig{Server: callee.conn.LocalAddr().(*net.UDPAddr), Identity: "test-extension", Password: "synthetic-password", Destination: "+14155550123", AdvertiseIP: net.ParseIP("127.0.0.1"), MediaBindIP: net.ParseIP("127.0.0.1"), Deadline: time.Second, Script: scripted.Config{Greeting: makeToneFrames(880, 20), MaxFrames: 32, IdleTimeout: time.Second}, OnEvent: func(event DialEvent) { events = append(events, event) }})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 || events[len(events)-1].Outcome != "remote_hangup" {
		t.Fatalf("events=%+v", events)
	}
}
