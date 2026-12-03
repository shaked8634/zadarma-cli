package sip

import (
	"context"
	"errors"
	"math"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/zadarma/zadarma-cli/internal/voice"
	"github.com/zadarma/zadarma-cli/internal/voice/conversation"
	"github.com/zadarma/zadarma-cli/internal/voice/media"
	"github.com/zadarma/zadarma-cli/internal/voice/scripted"
)

type independentCaller struct {
	ua      *sipgo.UserAgent
	client  *sipgo.Client
	server  *sipgo.Server
	dialogs *sipgo.DialogClientCache
	conn    *net.UDPConn
	done    chan error
}

func newIndependentCaller(t *testing.T) *independentCaller {
	t.Helper()
	ua, err := sipgo.NewUA(sipgo.WithUserAgent("loopback-caller"))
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
	client, err := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"), sipgo.WithClientConnectionAddr("127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	contact := sip.ContactHeader{Address: sip.Uri{Scheme: "sip", User: "caller", Host: "127.0.0.1", Port: conn.LocalAddr().(*net.UDPAddr).Port}}
	dialogs := sipgo.NewDialogClientCache(client, contact)
	server.OnBye(func(req *sip.Request, tx sip.ServerTransaction) {
		if err := dialogs.ReadBye(req, tx); err != nil {
			_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusCallTransactionDoesNotExists, "Dialog not found", nil))
		}
	})
	c := &independentCaller{ua: ua, client: client, server: server, dialogs: dialogs, conn: conn, done: make(chan error, 1)}
	go func() { c.done <- server.ServeUDP(conn) }()
	return c
}
func (c *independentCaller) close() { _ = c.conn.Close(); _ = c.ua.Close(); <-c.done }
func (c *independentCaller) invite(ctx context.Context, addr *net.UDPAddr) (*sipgo.DialogClientSession, *media.Session, error) {
	m, err := media.NewSession(media.Config{BindAddress: &net.UDPAddr{IP: net.ParseIP("127.0.0.1")}, Codec: media.PCMU})
	if err != nil {
		return nil, nil, err
	}
	offer, err := media.BuildSDP(media.SDPConfig{BindAddress: m.LocalAddr(), AdvertisedIP: net.ParseIP("127.0.0.1"), MediaPort: m.LocalAddr().Port, Codecs: media.SupportedCodecs()})
	if err != nil {
		_ = m.Close()
		return nil, nil, err
	}
	target := sip.Uri{Scheme: "sip", User: "extension-1", Host: addr.IP.String(), Port: addr.Port}
	dlg, err := c.dialogs.Invite(ctx, target, offer)
	if err != nil {
		_ = m.Close()
		return nil, nil, err
	}
	return dlg, m, nil
}
func (c *independentCaller) answer(ctx context.Context, dlg *sipgo.DialogClientSession, m *media.Session) error {
	if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{}); err != nil {
		return err
	}
	neg, err := media.NegotiateSDP(dlg.InviteResponse.Body(), media.SupportedCodecs())
	if err != nil {
		return err
	}
	if err = m.SetNegotiatedCodec(neg.Codec); err != nil {
		return err
	}
	if err = m.SetRemote(neg.RemoteAddr); err != nil {
		return err
	}
	return dlg.Ack(ctx)
}

func TestRegisteredInboundRepeatedTwoWayCalls(t *testing.T) {
	registrar := startMockRegistrar(t, "extension-1", "synthetic-password")
	defer registrar.close()
	service, err := NewInbound(testInboundConfig(true))
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = service.Close() }()
	rc, err := NewRegistrarClient(RegistrarConfig{Address: registrar.conn.LocalAddr().(*net.UDPAddr), Username: "extension-1", Password: "synthetic-password", ContactHost: "127.0.0.1", ContactPort: service.LocalAddr().Port})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	regCtx, regCancel := context.WithTimeout(context.Background(), time.Second)
	if _, err := rc.Register(regCtx, 5*time.Second); err != nil {
		regCancel()
		t.Fatal(err)
	}
	regCancel()
	requests, authorized, _ := registrar.stats()
	if requests != 2 || authorized != 1 {
		t.Fatalf("mock registrar requests=%d authorized=%d", requests, authorized)
	}
	peer := newIndependentCaller(t)
	defer peer.close()
	for attempt := 0; attempt < 2; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		dlg, callerMedia, err := peer.invite(ctx, service.LocalAddr())
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		if err := peer.answer(ctx, dlg, callerMedia); err != nil {
			_ = callerMedia.Close()
			cancel()
			t.Fatalf("answer call %d: %v", attempt+1, err)
		}
		greeting := receiveFrames(t, ctx, callerMedia, 3)
		if hz := estimateHz(greeting); math.Abs(hz-880) > 120 {
			t.Fatalf("greeting tone %.1f Hz", hz)
		}
		for i := 0; i < 5; i++ {
			if err := callerMedia.Send(ctx, tone(440, i)); err != nil {
				t.Fatal(err)
			}
		}
		for i := 0; i < 2; i++ {
			if err := callerMedia.Send(ctx, voice.Frame{}); err != nil {
				t.Fatal(err)
			}
		}
		echo := receiveFrames(t, ctx, callerMedia, 7)
		if hz := estimateHz(echo[:5]); math.Abs(hz-440) > 80 {
			t.Fatalf("echo tone %.1f Hz", hz)
		}
		select {
		case <-dlg.Context().Done():
		case <-ctx.Done():
			t.Fatalf("call %d did not receive server hangup", attempt+1)
		}
		cleanupDeadline := time.Now().Add(time.Second)
		for len(service.slots) != 0 && time.Now().Before(cleanupDeadline) {
			time.Sleep(time.Millisecond)
		}
		if len(service.slots) != 0 {
			t.Fatalf("call %d slot was not released", attempt+1)
		}
		stats := callerMedia.Stats()
		if stats.SentPackets != 7 || stats.ReceivedPackets != 10 {
			t.Fatalf("call %d RTP counts=%+v", attempt+1, stats)
		}
		cancel()
		_ = callerMedia.Close()
	}
	if err := rc.Unregister(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, authorized, expiries := registrar.stats()
	if authorized != 2 || expiries[len(expiries)-1] != 0 {
		t.Fatalf("registrar authorized=%d expiries=%v", authorized, expiries)
	}
}

func TestInboundConversationSyntheticPeerAudio(t *testing.T) {
	var eventMu sync.Mutex
	var events []CallEvent
	cfg := testInboundConfig(true)
	cfg.OnEvent = func(e CallEvent) { eventMu.Lock(); events = append(events, e); eventMu.Unlock() }
	engine, err := testConversationEngine("greeting inbound")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Conversation = engine
	service, err := NewInbound(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = service.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = service.Close() }()
	peer := newIndependentCaller(t)
	defer peer.close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	dlg, m, err := peer.invite(ctx, service.LocalAddr())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	if err = peer.answer(ctx, dlg, m); err != nil {
		t.Fatal(err)
	}
	greeting := receiveFrames(t, ctx, m, 3)
	if hz := estimateHz(greeting); math.Abs(hz-880) > 120 {
		t.Fatalf("conversation greeting tone %.1f Hz", hz)
	}
	for i := 0; i < 5; i++ {
		if err = m.Send(ctx, tone(440, i)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err = m.Send(ctx, voice.Frame{}); err != nil {
			t.Fatal(err)
		}
	}
	response := receiveFrames(t, ctx, m, 7)
	if hz := estimateHz(response); math.Abs(hz-440) > 80 {
		t.Fatalf("conversation response tone %.1f Hz", hz)
	}
	select {
	case <-dlg.Context().Done():
	case <-ctx.Done():
		t.Fatal("conversation call did not hang up")
	}
	eventDeadline := time.Now().Add(time.Second)
	for time.Now().Before(eventDeadline) {
		eventMu.Lock()
		ready := len(events) >= 3 && events[len(events)-1].State == "terminal"
		eventMu.Unlock()
		if ready {
			break
		}
		time.Sleep(time.Millisecond)
	}
	eventMu.Lock()
	defer eventMu.Unlock()
	if len(events) < 3 || events[0].State != "ringing" || events[1].State != "answered" || events[len(events)-1].Outcome != "media_timeout" || events[len(events)-1].LocalCallID == "" || events[len(events)-1].Media.SentPackets == 0 || events[len(events)-1].Media.ReceivedPackets == 0 {
		t.Fatalf("conversation call events=%+v", events)
	}
}

func TestControlledRestartWhileIdleAndDuringCallReleasesSockets(t *testing.T) {
	first, err := NewInbound(testInboundConfig(true))
	if err != nil {
		t.Fatal(err)
	}
	if err = first.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	addr := first.LocalAddr()
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}
	secondCfg := testInboundConfig(true)
	secondCfg.ListenAddress = addr
	second, err := NewInbound(secondCfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = second.Start(context.Background()); err != nil {
		t.Fatalf("idle restart failed: %v", err)
	}
	peer := newIndependentCaller(t)
	defer peer.close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	dlg, m, err := peer.invite(ctx, second.LocalAddr())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	if err = peer.answer(ctx, dlg, m); err != nil {
		t.Fatal(err)
	}
	receiveFrames(t, ctx, m, 1)
	neg, err := media.NegotiateSDP(dlg.InviteResponse.Body(), media.SupportedCodecs())
	if err != nil {
		t.Fatal(err)
	}
	mediaAddr := neg.RemoteAddr
	if err = second.Close(); err != nil {
		t.Fatalf("active call shutdown: %v", err)
	}
	select {
	case <-dlg.Context().Done():
	case <-ctx.Done():
		t.Fatal("active dialog did not close during service stop")
	}
	mediaConn, err := net.ListenUDP("udp4", mediaAddr)
	if err != nil {
		t.Fatalf("RTP socket %v remained bound after stop: %v", mediaAddr, err)
	}
	_ = mediaConn.Close()
	thirdCfg := testInboundConfig(true)
	thirdCfg.ListenAddress = addr
	third, err := NewInbound(thirdCfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = third.Start(context.Background()); err != nil {
		t.Fatalf("restart after active call failed: %v", err)
	}
	if err = third.Close(); err != nil {
		t.Fatal(err)
	}
}

type sipToneSynth struct{}

func (sipToneSynth) Synthesize(ctx context.Context, text string) ([]voice.Frame, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.HasPrefix(text, "greeting") {
		return makeToneFrames(880, 3), nil
	}
	return makeToneFrames(440, 7), nil
}
func testConversationEngine(greeting string) (*conversation.Engine, error) {
	return conversation.New(conversation.Config{Transcriber: conversation.SyntheticTranscriber{Text: "hello"}, Responder: conversation.DeterministicResponder{}, Synthesizer: sipToneSynth{}, Greeting: greeting, MaxFrames: 32, SilenceFrames: 2, SilenceThreshold: 500, IdleTimeout: 350 * time.Millisecond, MaxDuration: 3 * time.Second})
}

func TestInboundCancellationMissedBusyAndRemoteHangup(t *testing.T) {
	t.Run("CANCEL before answer", func(t *testing.T) {
		service, err := NewInbound(testInboundConfig(true))
		if err != nil {
			t.Fatal(err)
		}
		service.cfg.AnswerDelay = 500 * time.Millisecond
		if err := service.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = service.Close() }()
		peer := newIndependentCaller(t)
		defer peer.close()
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		dlg, m, err := peer.invite(context.Background(), service.LocalAddr())
		if err != nil {
			t.Fatal(err)
		}
		err = dlg.WaitAnswer(ctx, sipgo.AnswerOptions{})
		_ = m.Close()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("cancel err=%v", err)
		}
		deadline := time.Now().Add(time.Second)
		for len(service.slots) != 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if len(service.slots) != 0 {
			t.Fatal("call slot was not released after CANCEL")
		}
	})
	t.Run("missed call", func(t *testing.T) {
		cfg := testInboundConfig(false)
		cfg.RingTimeout = 50 * time.Millisecond
		service, err := NewInbound(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := service.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = service.Close() }()
		peer := newIndependentCaller(t)
		defer peer.close()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		dlg, m, err := peer.invite(ctx, service.LocalAddr())
		if err != nil {
			t.Fatal(err)
		}
		err = dlg.WaitAnswer(ctx, sipgo.AnswerOptions{})
		_ = m.Close()
		var response *sipgo.ErrDialogResponse
		if !errors.As(err, &response) || response.Res.StatusCode != sip.StatusTemporarilyUnavailable {
			t.Fatalf("missed response=%v", err)
		}
	})
	t.Run("busy second caller and hangup during greeting then reuse", func(t *testing.T) {
		service, err := NewInbound(testInboundConfig(true))
		if err != nil {
			t.Fatal(err)
		}
		service.cfg.Script.Greeting = makeToneFrames(880, 20)
		if err := service.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = service.Close() }()
		first := newIndependentCaller(t)
		defer first.close()
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		dlg, m, err := first.invite(ctx, service.LocalAddr())
		if err != nil {
			t.Fatal(err)
		}
		if err = first.answer(ctx, dlg, m); err != nil {
			t.Fatal(err)
		}
		receiveFrames(t, ctx, m, 1)
		second := newIndependentCaller(t)
		defer second.close()
		busyCtx, busyCancel := context.WithTimeout(context.Background(), time.Second)
		busyDlg, busyMedia, err := second.invite(busyCtx, service.LocalAddr())
		if err != nil {
			t.Fatal(err)
		}
		err = busyDlg.WaitAnswer(busyCtx, sipgo.AnswerOptions{})
		_ = busyMedia.Close()
		busyCancel()
		var response *sipgo.ErrDialogResponse
		if !errors.As(err, &response) || response.Res.StatusCode != sip.StatusBusyHere {
			t.Fatalf("busy response=%v", err)
		}
		byeCtx, byeCancel := context.WithTimeout(context.Background(), time.Second)
		if err := dlg.Bye(byeCtx); err != nil {
			t.Fatal(err)
		}
		byeCancel()
		select {
		case <-dlg.Context().Done():
		case <-ctx.Done():
			t.Fatal("remote hangup did not end caller dialog")
		}
		_ = m.Close()
		deadline := time.Now().Add(time.Second)
		for len(service.slots) != 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if len(service.slots) != 0 {
			t.Fatal("inbound call slot was not released after remote hangup")
		}
		// A second answered call proves CANCEL/BYE paths released the one-call slot and media resources.
		dlg2, m2, err := second.invite(ctx, service.LocalAddr())
		if err != nil {
			t.Fatal(err)
		}
		if err = second.answer(ctx, dlg2, m2); err != nil {
			t.Fatal(err)
		}
		_ = receiveFrames(t, ctx, m2, 20)
		if err := dlg2.Bye(ctx); err != nil {
			t.Fatal(err)
		}
		_ = m2.Close()
	})
}

func testInboundConfig(auto bool) InboundConfig {
	return InboundConfig{ListenAddress: &net.UDPAddr{IP: net.ParseIP("127.0.0.1")}, AdvertisedHost: "127.0.0.1", SIPUser: "extension-1", MediaBindIP: net.ParseIP("127.0.0.1"), RingTimeout: 100 * time.Millisecond, AutoAnswer: auto, AnswerDelay: 30 * time.Millisecond, Script: scripted.Config{Greeting: makeToneFrames(880, 3), MaxFrames: 32, SilenceFrames: 2, SilenceThreshold: 500, IdleTimeout: 2 * time.Second}}
}
func makeToneFrames(hz float64, count int) []voice.Frame {
	frames := make([]voice.Frame, count)
	for i := range frames {
		for j := range frames[i] {
			sample := i*voice.FrameSamples + j
			frames[i][j] = int16(9000 * math.Sin(2*math.Pi*hz*float64(sample)/voice.SampleRate))
		}
	}
	return frames
}
func tone(hz float64, frame int) voice.Frame { return makeToneFrames(hz, frame+1)[frame] }
func receiveFrames(t *testing.T, ctx context.Context, s *media.Session, count int) []voice.Frame {
	t.Helper()
	frames := make([]voice.Frame, 0, count)
	for len(frames) < count {
		frame, err := s.Receive(ctx)
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, frame)
	}
	return frames
}
func estimateHz(frames []voice.Frame) float64 {
	crossings := 0
	var last int16
	for fi, frame := range frames {
		for i, sample := range frame {
			if fi == 0 && i == 0 {
				last = sample
				continue
			}
			if sample >= 0 && last < 0 || sample < 0 && last >= 0 {
				crossings++
			}
			last = sample
		}
	}
	return float64(crossings) / (2 * float64(len(frames)*voice.FrameSamples) / voice.SampleRate)
}

var _ = strings.Contains
