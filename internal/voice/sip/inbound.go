package sip

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/zadarma/zadarma-cli/internal/voice"
	"github.com/zadarma/zadarma-cli/internal/voice/conversation"
	"github.com/zadarma/zadarma-cli/internal/voice/media"
	"github.com/zadarma/zadarma-cli/internal/voice/scripted"
)

type InboundConfig struct {
	ListenAddress  *net.UDPAddr
	AdvertisedHost string
	SIPUser        string
	MediaBindIP    net.IP
	RingTimeout    time.Duration
	AutoAnswer     bool
	AnswerDelay    time.Duration
	Script         scripted.Config
	Conversation   *conversation.Engine
	OnEvent        func(CallEvent)
}

type activeCall struct {
	dialog *sipgo.DialogServerSession
	media  *media.Session
}

// Inbound accepts a single registered extension call at a time.
type Inbound struct {
	cfg       InboundConfig
	ua        *sipgo.UserAgent
	client    *sipgo.Client
	server    *sipgo.Server
	dialogs   *sipgo.DialogServerCache
	conn      *net.UDPConn
	addr      *net.UDPAddr
	ctx       context.Context
	cancel    context.CancelFunc
	serveDone chan error
	slots     chan struct{}
	callsMu   sync.Mutex
	calls     map[string]*activeCall
	callWG    sync.WaitGroup
	closeOnce sync.Once
}

func NewInbound(cfg InboundConfig) (*Inbound, error) {
	if cfg.ListenAddress == nil || cfg.ListenAddress.Port < 0 || cfg.ListenAddress.Port > 65535 {
		return nil, fmt.Errorf("valid SIP listen address required")
	}
	if net.ParseIP(cfg.AdvertisedHost) == nil || net.ParseIP(cfg.AdvertisedHost).To4() == nil {
		return nil, fmt.Errorf("advertised SIP/media host must be IPv4")
	}
	if cfg.SIPUser == "" {
		return nil, fmt.Errorf("SIP user is required")
	}
	if cfg.MediaBindIP == nil {
		cfg.MediaBindIP = net.IPv4zero
	}
	if cfg.RingTimeout <= 0 {
		cfg.RingTimeout = 20 * time.Second
	}
	if cfg.AnswerDelay <= 0 {
		cfg.AnswerDelay = 100 * time.Millisecond
	}
	ua, err := sipgo.NewUA(sipgo.WithUserAgent(cfg.SIPUser))
	if err != nil {
		return nil, fmt.Errorf("create inbound user agent: %w", err)
	}
	client, err := sipgo.NewClient(ua)
	if err != nil {
		_ = ua.Close()
		return nil, fmt.Errorf("create inbound client: %w", err)
	}
	server, err := sipgo.NewServer(ua)
	if err != nil {
		_ = ua.Close()
		return nil, fmt.Errorf("create inbound SIP server: %w", err)
	}
	s := &Inbound{cfg: cfg, ua: ua, client: client, server: server, serveDone: make(chan error, 1), slots: make(chan struct{}, 1), calls: make(map[string]*activeCall)}
	server.OnInvite(s.handleInvite)
	server.OnAck(func(req *sip.Request, tx sip.ServerTransaction) {
		if s.dialogs != nil {
			if err := s.dialogs.ReadAck(req, tx); err != nil {
				_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusCallTransactionDoesNotExists, "Dialog not found", nil))
			}
		}
	})
	server.OnBye(s.handleBye)
	return s, nil
}

func (s *Inbound) Start(parent context.Context) error {
	if s.conn != nil {
		return fmt.Errorf("inbound service already started")
	}
	conn, err := net.ListenUDP("udp", s.cfg.ListenAddress)
	if err != nil {
		return fmt.Errorf("bind SIP socket: %w", err)
	}
	s.conn = conn
	s.addr = cloneUDPAddr(conn.LocalAddr().(*net.UDPAddr))
	s.ctx, s.cancel = context.WithCancel(parent)
	contact := sip.ContactHeader{Address: sip.Uri{Scheme: "sip", User: s.cfg.SIPUser, Host: s.cfg.AdvertisedHost, Port: s.addr.Port}}
	s.dialogs = sipgo.NewDialogServerCache(s.client, contact)
	go func() { err := s.server.ServeUDP(conn); s.serveDone <- err }()
	return nil
}

func (s *Inbound) LocalAddr() *net.UDPAddr { return cloneUDPAddr(s.addr) }

func (s *Inbound) handleInvite(req *sip.Request, tx sip.ServerTransaction) {
	localID := newLocalCallID()
	started := time.Now()
	emit := func(event CallEvent) {
		if s.cfg.OnEvent != nil {
			event.Type = "call"
			event.Direction = "inbound"
			event.LocalCallID = localID
			event.Timestamp = time.Now().UTC()
			event.ElapsedMS = time.Since(started).Milliseconds()
			if event.State == "terminal" {
				event.ActiveCalls = 0
			} else {
				event.ActiveCalls = s.ActiveCalls()
			}
			s.cfg.OnEvent(event)
		}
	}
	select {
	case s.slots <- struct{}{}:
	default:
		emit(CallEvent{State: "busy", Outcome: "busy"})
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusBusyHere, "Busy Here", nil))
		return
	}
	s.callWG.Add(1)
	defer s.callWG.Done()
	defer func() { <-s.slots }()
	negotiated, err := media.NegotiateSDP(req.Body(), media.SupportedCodecs())
	if err != nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusNotAcceptableHere, "Not Acceptable Here", nil))
		return
	}
	mediaSession, err := media.NewSession(media.Config{BindAddress: &net.UDPAddr{IP: s.cfg.MediaBindIP}, Codec: negotiated.Codec})
	if err != nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusInternalServerError, "Media Error", nil))
		return
	}
	defer func() { _ = mediaSession.Close() }()
	if err = mediaSession.SetRemote(negotiated.RemoteAddr); err != nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusNotAcceptableHere, "Invalid Media Address", nil))
		return
	}
	dialog, err := s.dialogs.ReadInvite(req, tx)
	if err != nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusBadRequest, "Invalid Dialog", nil))
		return
	}
	call := &activeCall{dialog: dialog, media: mediaSession}
	s.callsMu.Lock()
	s.calls[dialog.ID] = call
	s.callsMu.Unlock()
	defer func() { s.callsMu.Lock(); delete(s.calls, dialog.ID); s.callsMu.Unlock(); _ = dialog.Close() }()
	terminal := false
	outcome := "failed"
	defer func() {
		if !terminal {
			emit(CallEvent{State: "terminal", Outcome: outcome, Media: mediaSession.Stats()})
		}
	}()
	if err = dialog.Respond(sip.StatusRinging, "Ringing", nil); err != nil {
		return
	}
	emit(CallEvent{State: "ringing"})
	answer, err := media.BuildSDP(media.SDPConfig{BindAddress: mediaSession.LocalAddr(), AdvertisedIP: net.ParseIP(s.cfg.AdvertisedHost), MediaPort: mediaSession.LocalAddr().Port, Codecs: []media.Codec{negotiated.Codec}})
	if err != nil {
		_ = dialog.Respond(sip.StatusInternalServerError, "SDP Error", nil)
		return
	}
	if s.cfg.AutoAnswer {
		answerTimer := time.NewTimer(s.cfg.AnswerDelay)
		defer answerTimer.Stop()
		select {
		case <-answerTimer.C:
		case <-dialog.Context().Done():
			outcome = "cancelled"
			return
		case <-s.ctx.Done():
			outcome = "shutdown"
			return
		}
	} else {
		ringTimer := time.NewTimer(s.cfg.RingTimeout)
		defer ringTimer.Stop()
		select {
		case <-ringTimer.C:
			outcome = "no_answer"
			_ = dialog.Respond(sip.StatusTemporarilyUnavailable, "No Answer", nil)
			return
		case <-dialog.Context().Done():
			outcome = "cancelled"
			return
		case <-s.ctx.Done():
			outcome = "shutdown"
			return
		}
	}
	if err = dialog.RespondSDP(answer); err != nil {
		return
	}
	emit(CallEvent{State: "answered"})
	callCtx, cancel := context.WithCancel(s.ctx)
	stop := context.AfterFunc(dialog.Context(), cancel)
	defer func() { stop(); cancel() }()
	if s.cfg.Conversation != nil {
		err = s.cfg.Conversation.Run(callCtx, mediaSession)
	} else {
		err = scripted.Run(callCtx, mediaSession, s.cfg.Script)
	}
	if err != nil {
		if errors.Is(err, conversation.ErrMediaTimeout) {
			outcome = "media_timeout"
		} else if errors.Is(err, conversation.ErrDurationLimit) {
			outcome = "duration_limit"
		} else if errors.Is(err, scripted.ErrNoSpeech) {
			outcome = "no_speech"
		} else if errors.Is(err, voice.ErrClosed) {
			outcome = "remote_hangup"
		} else if errors.Is(err, context.DeadlineExceeded) {
			outcome = "media_timeout"
		}
		byeCtx, byeCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer byeCancel()
		_ = dialog.Bye(byeCtx)
		emit(CallEvent{State: "terminal", Outcome: outcome, Media: mediaSession.Stats()})
		terminal = true
		return
	}
	byeCtx, byeCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer byeCancel()
	_ = dialog.Bye(byeCtx)
	outcome = "completed"
	emit(CallEvent{State: "terminal", Outcome: outcome, Media: mediaSession.Stats()})
	terminal = true
}

func (s *Inbound) ActiveCalls() int { s.callsMu.Lock(); defer s.callsMu.Unlock(); return len(s.calls) }

func (s *Inbound) handleBye(req *sip.Request, tx sip.ServerTransaction) {
	if s.dialogs == nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusCallTransactionDoesNotExists, "Dialog not found", nil))
		return
	}
	dialog, err := s.dialogs.MatchDialogRequest(req)
	if err == nil {
		s.callsMu.Lock()
		call := s.calls[dialog.ID]
		s.callsMu.Unlock()
		if call != nil {
			call.media.NotifyRemoteHangup()
		}
	}
	if err = s.dialogs.ReadBye(req, tx); err != nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusCallTransactionDoesNotExists, "Dialog not found", nil))
	}
}

func (s *Inbound) Close() error {
	var closeErr error
	s.closeOnce.Do(func() {
		if s.cancel != nil {
			s.cancel()
		}
		s.callsMu.Lock()
		for _, call := range s.calls {
			call.media.NotifyRemoteHangup()
		}
		s.callsMu.Unlock()
		if s.conn != nil {
			_ = s.conn.Close()
		}
		if s.conn != nil {
			<-s.serveDone
		}
		s.callWG.Wait()
		if s.ua != nil {
			closeErr = s.ua.Close()
		}
	})
	return closeErr
}

var _ voice.Session = (*media.Session)(nil)

func cloneUDPAddr(addr *net.UDPAddr) *net.UDPAddr {
	if addr == nil {
		return nil
	}
	return &net.UDPAddr{IP: append(net.IP(nil), addr.IP...), Port: addr.Port, Zone: addr.Zone}
}
