package sip

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/zadarma/zadarma-cli/internal/voice"
	"github.com/zadarma/zadarma-cli/internal/voice/conversation"
	"github.com/zadarma/zadarma-cli/internal/voice/media"
	"github.com/zadarma/zadarma-cli/internal/voice/scripted"
)

type DialEvent struct {
	Type        string      `json:"type"`
	State       string      `json:"state,omitempty"`
	Outcome     string      `json:"outcome,omitempty"`
	Destination string      `json:"destination,omitempty"`
	StatusCode  int         `json:"status_code,omitempty"`
	ElapsedMS   int64       `json:"elapsed_ms"`
	LateAnswer  bool        `json:"late_answer,omitempty"`
	CleanupOK   bool        `json:"cleanup_ok,omitempty"`
	LocalCallID string      `json:"local_call_id"`
	Media       media.Stats `json:"media,omitempty"`
}

type DialConfig struct {
	Server       *net.UDPAddr
	Identity     string
	Password     string
	Destination  string
	AdvertiseIP  net.IP
	MediaBindIP  net.IP
	Deadline     time.Duration
	Script       scripted.Config
	Conversation *conversation.Engine
	OnEvent      func(DialEvent)
}

var encodedCredential = regexp.MustCompile(`%[0-9a-fA-F]{2}`)

func ValidateSIPCredentials(identity, password string) error {
	if strings.TrimSpace(identity) == "" || password == "" {
		return fmt.Errorf("SIP identity and password are required")
	}
	if strings.ContainsAny(identity, "@/?#%") || encodedCredential.MatchString(password) || strings.IndexFunc(identity+password, func(r rune) bool { return r < 0x20 }) >= 0 {
		return fmt.Errorf("SIP credentials contain forbidden characters")
	}
	return nil
}

// NormalizeDestination accepts international digits with common formatting and
// returns an E.164-like + prefix after local validation.
func NormalizeDestination(raw string) (string, error) {
	if strings.ContainsAny(raw, "?#") || strings.TrimSpace(raw) != raw {
		return "", fmt.Errorf("destination contains forbidden characters")
	}
	var digits strings.Builder
	for _, r := range raw {
		switch {
		case r >= '0' && r <= '9':
			digits.WriteRune(r)
		case r == '+' && digits.Len() == 0:
		case r == ' ' || r == '-' || r == '(' || r == ')' || r == '.':
		default:
			return "", fmt.Errorf("destination must be a phone number")
		}
	}
	value := strings.TrimPrefix(digits.String(), "00")
	if len(value) < 8 || len(value) > 15 || value[0] == '0' {
		return "", fmt.Errorf("destination must contain 8 to 15 international digits")
	}
	return "+" + value, nil
}

// Dial originates one SIP call. It never retries after a timeout or uncertain
// transaction result; domain call outcomes are emitted as a single terminal event.
func Dial(parent context.Context, cfg DialConfig) error {
	if cfg.Server == nil || cfg.Server.IP == nil || cfg.Server.Port < 1 || cfg.Server.Port > 65535 {
		return fmt.Errorf("a resolved SIP server address is required")
	}
	if err := ValidateSIPCredentials(cfg.Identity, cfg.Password); err != nil {
		return err
	}
	destination, err := NormalizeDestination(cfg.Destination)
	if err != nil {
		return err
	}
	if cfg.AdvertiseIP == nil || cfg.AdvertiseIP.To4() == nil {
		return fmt.Errorf("a local advertised IPv4 address is required")
	}
	if cfg.MediaBindIP == nil {
		cfg.MediaBindIP = net.IPv4zero
	}
	if cfg.MediaBindIP.To4() == nil {
		return fmt.Errorf("a local media IPv4 address is required")
	}
	if cfg.Deadline <= 0 {
		cfg.Deadline = 30 * time.Second
	}
	var mediaSession *media.Session
	started := time.Now()
	localCallID := newLocalCallID()
	emit := func(event DialEvent) {
		if cfg.OnEvent != nil {
			event.Destination = destination
			event.LocalCallID = localCallID
			event.ElapsedMS = time.Since(started).Milliseconds()
			if event.Type == "terminal" && mediaSession != nil {
				event.Media = mediaSession.Stats()
			}
			cfg.OnEvent(event)
		}
	}
	callCtx, cancel := context.WithTimeout(parent, cfg.Deadline)
	defer cancel()

	ua, err := sipgo.NewUA(sipgo.WithUserAgent(cfg.Identity))
	if err != nil {
		return fmt.Errorf("create outbound SIP user agent: %w", err)
	}
	client, err := sipgo.NewClient(ua, sipgo.WithClientHostname(cfg.AdvertiseIP.String()))
	if err != nil {
		_ = ua.Close()
		return fmt.Errorf("create outbound SIP client: %w", err)
	}
	server, err := sipgo.NewServer(ua)
	if err != nil {
		_ = ua.Close()
		return fmt.Errorf("create outbound SIP server: %w", err)
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		_ = ua.Close()
		return fmt.Errorf("bind outbound SIP socket: %w", err)
	}
	serveDone := make(chan error, 1)
	localPort := conn.LocalAddr().(*net.UDPAddr).Port
	contact := sip.ContactHeader{Address: sip.Uri{Scheme: "sip", User: cfg.Identity, Host: cfg.AdvertiseIP.String(), Port: localPort}}
	dialogs := sipgo.NewDialogClientCache(client, contact)
	server.OnBye(func(req *sip.Request, tx sip.ServerTransaction) {
		_, matchErr := dialogs.MatchRequestDialog(req)
		if matchErr == nil && mediaSession != nil {
			mediaSession.NotifyRemoteHangup()
		}
		if byeErr := dialogs.ReadBye(req, tx); byeErr != nil {
			_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusCallTransactionDoesNotExists, "Dialog not found", nil))
		}
	})
	go func() { serveDone <- server.ServeUDP(conn) }()
	defer func() {
		_ = conn.Close()
		_ = ua.Close()
		<-serveDone
	}()

	mediaSession, err = media.NewSession(media.Config{BindAddress: &net.UDPAddr{IP: cfg.MediaBindIP}, Codec: media.PCMU})
	if err != nil {
		return err
	}
	defer func() { _ = mediaSession.Close() }()
	offer, err := media.BuildSDP(media.SDPConfig{BindAddress: mediaSession.LocalAddr(), AdvertisedIP: cfg.AdvertiseIP, MediaPort: mediaSession.LocalAddr().Port, Codecs: media.SupportedCodecs()})
	if err != nil {
		return err
	}
	target := sip.Uri{Scheme: "sip", User: destination, Host: cfg.Server.IP.String(), Port: cfg.Server.Port}
	identityURI := sip.Uri{Scheme: "sip", User: cfg.Identity, Host: cfg.AdvertiseIP.String(), Port: localPort}
	from := &sip.FromHeader{Address: identityURI, Params: sip.NewParams()}
	from.Params.Add("tag", sip.GenerateTagN(16))
	to := &sip.ToHeader{Address: target}
	callID := sip.CallIDHeader(localCallID + "@" + cfg.AdvertiseIP.String())
	cseq := sip.CSeqHeader{SeqNo: 1, MethodName: sip.INVITE}
	maxForwards := sip.MaxForwardsHeader(70)
	dlg, err := dialogs.Invite(callCtx, target, offer, from, to, &callID, &cseq, &maxForwards)
	if err != nil {
		outcome := "indeterminate"
		if errors.Is(parent.Err(), context.Canceled) {
			outcome = "cancelled"
		} else if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			outcome = "no_answer"
		}
		emit(DialEvent{Type: "terminal", Outcome: outcome, CleanupOK: true})
		return nil
	}
	defer func() { _ = dlg.Close() }()
	emit(DialEvent{Type: "state", State: "dialing"})
	var ackedResponse *sip.Response
	answerErr := dlg.WaitAnswer(callCtx, sipgo.AnswerOptions{Username: cfg.Identity, Password: cfg.Password, OnResponse: func(response *sip.Response) error {
		if response.StatusCode == sip.StatusRinging || response.StatusCode == 183 {
			emit(DialEvent{Type: "state", State: "ringing", StatusCode: response.StatusCode})
		}
		if response.StatusCode >= 300 {
			if err := sendNon2xxAck(client, dlg.InviteRequest, response); err != nil {
				return err
			}
			ackedResponse = response
		}
		return nil
	}})
	if answerErr != nil {
		if response := dlg.InviteResponse; response != nil && response.IsSuccess() {
			lateCtx, lateCancel := context.WithTimeout(context.Background(), 2*time.Second)
			ackErr := dlg.Ack(lateCtx)
			byeErr := dlg.Bye(lateCtx)
			lateCancel()
			cleanupOK := ackErr == nil && byeErr == nil
			outcome := "no_answer"
			if errors.Is(parent.Err(), context.Canceled) {
				outcome = "cancelled"
			}
			emit(DialEvent{Type: "terminal", Outcome: outcome, StatusCode: response.StatusCode, LateAnswer: true, CleanupOK: cleanupOK})
			return nil
		}
		status := 0
		cleanupOK := true
		var responseErr *sipgo.ErrDialogResponse
		if errors.As(answerErr, &responseErr) && responseErr.Res != nil {
			status = responseErr.Res.StatusCode
		}
		if status == 0 && dlg.InviteResponse != nil {
			status = dlg.InviteResponse.StatusCode
		}
		if dlg.InviteResponse != nil && dlg.InviteResponse.StatusCode >= 300 && dlg.InviteResponse != ackedResponse {
			cleanupOK = sendNon2xxAck(client, dlg.InviteRequest, dlg.InviteResponse) == nil
		}
		outcome := "indeterminate"
		switch status {
		case sip.StatusBusyHere, 600:
			outcome = "busy"
		case sip.StatusRequestTimeout, sip.StatusTemporarilyUnavailable:
			outcome = "no_answer"
		case sip.StatusRequestTerminated:
			outcome = "no_answer"
		default:
			if status >= 300 {
				outcome = "rejected"
			}
		}
		if errors.Is(parent.Err(), context.Canceled) {
			outcome = "cancelled"
		} else if errors.Is(callCtx.Err(), context.DeadlineExceeded) && status == 0 {
			outcome = "no_answer"
		}
		emit(DialEvent{Type: "terminal", Outcome: outcome, StatusCode: status, CleanupOK: cleanupOK})
		return nil
	}

	negotiated, err := media.NegotiateSDP(dlg.InviteResponse.Body(), media.SupportedCodecs())
	if err != nil {
		cleanupOK := ackAndBye(dlg)
		emit(DialEvent{Type: "terminal", Outcome: "media_rejected", StatusCode: dlg.InviteResponse.StatusCode, CleanupOK: cleanupOK})
		return nil
	}
	if err = mediaSession.SetNegotiatedCodec(negotiated.Codec); err == nil {
		err = mediaSession.SetRemote(negotiated.RemoteAddr)
	}
	if err != nil {
		cleanupOK := ackAndBye(dlg)
		emit(DialEvent{Type: "terminal", Outcome: "media_rejected", StatusCode: dlg.InviteResponse.StatusCode, CleanupOK: cleanupOK})
		return nil
	}
	ackCtx, ackCancel := context.WithTimeout(context.Background(), 2*time.Second)
	err = dlg.Ack(ackCtx)
	ackCancel()
	if err != nil {
		emit(DialEvent{Type: "terminal", Outcome: "indeterminate", StatusCode: dlg.InviteResponse.StatusCode, CleanupOK: false})
		return nil
	}
	emit(DialEvent{Type: "state", State: "answered", StatusCode: dlg.InviteResponse.StatusCode})
	var runErr error
	if cfg.Conversation != nil {
		runErr = cfg.Conversation.Run(callCtx, mediaSession)
	} else {
		runErr = scripted.Run(callCtx, mediaSession, cfg.Script)
	}
	if errors.Is(runErr, voice.ErrClosed) {
		emit(DialEvent{Type: "terminal", Outcome: "remote_hangup", StatusCode: dlg.InviteResponse.StatusCode, CleanupOK: true})
		return nil
	}
	byeCtx, byeCancel := context.WithTimeout(context.Background(), 2*time.Second)
	byeErr := dlg.Bye(byeCtx)
	byeCancel()
	outcome := "completed"
	if errors.Is(runErr, conversation.ErrMediaTimeout) {
		outcome = "media_timeout"
	} else if errors.Is(runErr, conversation.ErrDurationLimit) {
		outcome = "duration_limit"
	} else if errors.Is(runErr, context.DeadlineExceeded) && callCtx.Err() == nil {
		outcome = "media_timeout"
	} else if errors.Is(runErr, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded) {
		outcome = "duration_limit"
	} else if errors.Is(parent.Err(), context.Canceled) {
		outcome = "cancelled"
	} else if errors.Is(runErr, scripted.ErrNoSpeech) {
		outcome = "no_speech"
	} else if runErr != nil {
		outcome = "failed"
	}
	emit(DialEvent{Type: "terminal", Outcome: outcome, StatusCode: dlg.InviteResponse.StatusCode, CleanupOK: byeErr == nil})
	return nil
}

func sendNon2xxAck(client *sipgo.Client, invite *sip.Request, response *sip.Response) error {
	ack := sip.NewRequest(sip.ACK, invite.Recipient)
	ack.AppendHeader(sip.HeaderClone(invite.Via()))
	ack.AppendHeader(sip.HeaderClone(invite.From()))
	ack.AppendHeader(sip.HeaderClone(response.To()))
	ack.AppendHeader(sip.HeaderClone(invite.CallID()))
	cseq := sip.HeaderClone(invite.CSeq()).(*sip.CSeqHeader)
	cseq.MethodName = sip.ACK
	ack.AppendHeader(cseq)
	sip.CopyHeaders("Route", invite, ack)
	ack.SetSource(invite.Source())
	ack.Laddr = invite.Laddr
	ack.SetTransport(invite.Transport())
	return client.WriteRequest(ack)
}

func ackAndBye(dialog *sipgo.DialogClientSession) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ackErr := dialog.Ack(ctx)
	byeErr := dialog.Bye(ctx)
	return ackErr == nil && byeErr == nil
}
