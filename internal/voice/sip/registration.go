package sip

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/icholy/digest"
)

type RegistrarConfig struct {
	Address     *net.UDPAddr
	Username    string
	Password    string
	ContactHost string
	ContactPort int
}

type RegistrarClient struct {
	config RegistrarConfig
	ua     *sipgo.UserAgent
	client *sipgo.Client
}

func NewRegistrarClient(cfg RegistrarConfig) (*RegistrarClient, error) {
	if cfg.Address == nil || cfg.Address.IP == nil || cfg.Address.Port < 1 || cfg.Address.Port > 65535 {
		return nil, fmt.Errorf("registrar address must be a resolved UDP address")
	}
	if strings.TrimSpace(cfg.Username) == "" || cfg.Password == "" || strings.TrimSpace(cfg.ContactHost) == "" || cfg.ContactPort < 1 || cfg.ContactPort > 65535 {
		return nil, fmt.Errorf("SIP username, password, contact host, and contact port are required")
	}
	ua, err := sipgo.NewUA(sipgo.WithUserAgent(cfg.Username))
	if err != nil {
		return nil, fmt.Errorf("create registrar user agent: %w", err)
	}
	client, err := sipgo.NewClient(ua, sipgo.WithClientHostname(cfg.ContactHost))
	if err != nil {
		_ = ua.Close()
		return nil, fmt.Errorf("create registrar client: %w", err)
	}
	return &RegistrarClient{config: cfg, ua: ua, client: client}, nil
}

// Register performs REGISTER and one RFC 2617 digest challenge retry.
func (r *RegistrarClient) Register(ctx context.Context, expires time.Duration) (time.Duration, error) {
	seconds := uint32(expires / time.Second)
	host := r.config.Address.IP.String()
	scheme := "sip"
	requestURI := sip.Uri{Scheme: scheme, Host: host, Port: r.config.Address.Port}
	aor := sip.Uri{Scheme: scheme, User: r.config.Username, Host: host, Port: r.config.Address.Port}
	req := sip.NewRequest(sip.REGISTER, requestURI)
	req.SetTransport("UDP")
	from := &sip.FromHeader{Address: aor, Params: sip.NewParams()}
	from.Params.Add("tag", sip.GenerateTagN(16))
	req.AppendHeader(from)
	req.AppendHeader(&sip.ToHeader{Address: aor})
	req.AppendHeader(&sip.ContactHeader{Address: sip.Uri{Scheme: scheme, User: r.config.Username, Host: r.config.ContactHost, Port: r.config.ContactPort}})
	exp := sip.ExpiresHeader(seconds)
	req.AppendHeader(&exp)
	tx, err := r.client.TransactionRequest(ctx, req, sipgo.ClientRequestRegisterBuild)
	if err != nil {
		return 0, fmt.Errorf("send REGISTER: %w", err)
	}
	res, err := receiveResponse(ctx, tx)
	tx.Terminate()
	if err != nil {
		return 0, fmt.Errorf("receive REGISTER response: %w", err)
	}
	if res.StatusCode == sip.StatusUnauthorized {
		header := res.GetHeader("WWW-Authenticate")
		if header == nil {
			return 0, fmt.Errorf("registrar challenge lacked WWW-Authenticate")
		}
		challenge, err := digest.ParseChallenge(header.Value())
		if err != nil {
			return 0, fmt.Errorf("parse registrar challenge")
		}
		credentials, err := digest.Digest(challenge, digest.Options{Method: "REGISTER", URI: req.Recipient.Addr(), Username: r.config.Username, Password: r.config.Password})
		if err != nil {
			return 0, fmt.Errorf("build REGISTER authorization")
		}
		retry := req.Clone()
		retry.RemoveHeader("Via")
		retry.AppendHeader(sip.NewHeader("Authorization", credentials.String()))
		tx, err = r.client.TransactionRequest(ctx, retry, sipgo.ClientRequestIncreaseCSEQ, sipgo.ClientRequestAddVia)
		if err != nil {
			return 0, fmt.Errorf("retry authenticated REGISTER: %w", err)
		}
		res, err = receiveResponse(ctx, tx)
		tx.Terminate()
		if err != nil {
			return 0, fmt.Errorf("receive authenticated REGISTER response: %w", err)
		}
	}
	if res.StatusCode != sip.StatusOK {
		return 0, fmt.Errorf("registrar returned SIP status %d", res.StatusCode)
	}
	if header := res.GetHeader("Expires"); header != nil {
		if value, err := strconv.Atoi(strings.TrimSpace(header.Value())); err == nil && value >= 0 {
			return time.Duration(value) * time.Second, nil
		}
	}
	return time.Duration(seconds) * time.Second, nil
}

func (r *RegistrarClient) Unregister(ctx context.Context) error {
	_, err := r.Register(ctx, 0)
	return err
}
func (r *RegistrarClient) Close() error {
	if r.client != nil {
		_ = r.client.Close()
	}
	if r.ua != nil {
		return r.ua.Close()
	}
	return nil
}

func receiveResponse(ctx context.Context, tx sip.ClientTransaction) (*sip.Response, error) {
	select {
	case response := <-tx.Responses():
		return response, nil
	case <-tx.Done():
		return nil, tx.Err()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type Registration interface {
	Register(context.Context, time.Duration) (time.Duration, error)
	Unregister(context.Context) error
}

type RegistrationEvent struct {
	Type      string    `json:"type"`
	State     string    `json:"state"`
	Timestamp time.Time `json:"timestamp"`
	Attempt   int       `json:"attempt"`
	RetryInMS int64     `json:"retry_in_ms,omitempty"`
}
type RegistrationPolicy struct {
	Expires, RefreshBefore, RetryMin, RetryMax, UnregisterTimeout time.Duration
	OnEvent                                                       func(RegistrationEvent)
}

// KeepRegistered refreshes ahead of expiry and retries transient failures with
// capped exponential backoff. Shutdown attempts one bounded unregister.
func KeepRegistered(ctx context.Context, registration Registration, policy RegistrationPolicy) error {
	if registration == nil {
		return fmt.Errorf("registrar is required")
	}
	if policy.Expires <= 0 {
		policy.Expires = 5 * time.Minute
	}
	if policy.RefreshBefore <= 0 {
		policy.RefreshBefore = 30 * time.Second
	}
	if policy.RetryMin <= 0 {
		policy.RetryMin = time.Second
	}
	if policy.RetryMax < policy.RetryMin {
		policy.RetryMax = 30 * time.Second
	}
	if policy.UnregisterTimeout <= 0 {
		policy.UnregisterTimeout = 3 * time.Second
	}
	backoff := policy.RetryMin
	registered := false
	attempt := 0
	emit := func(state string, retry time.Duration) {
		if policy.OnEvent != nil {
			policy.OnEvent(RegistrationEvent{Type: "registration", State: state, Timestamp: time.Now().UTC(), Attempt: attempt, RetryInMS: retry.Milliseconds()})
		}
	}
	for {
		attempt++
		expiry, err := registration.Register(ctx, policy.Expires)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			emit("retrying", backoff)
			if err = wait(ctx, backoff); err != nil {
				break
			}
			backoff = min(backoff*2, policy.RetryMax)
			continue
		}
		registered = true
		emit("registered", 0)
		backoff = policy.RetryMin
		if expiry <= 0 {
			expiry = policy.Expires
		}
		refresh := expiry - policy.RefreshBefore
		if refresh <= 0 {
			refresh = expiry / 2
		}
		if refresh < 50*time.Millisecond {
			refresh = 50 * time.Millisecond
		}
		if err = wait(ctx, refresh); err != nil {
			break
		}
	}
	if registered {
		unregisterCtx, cancel := context.WithTimeout(context.Background(), policy.UnregisterTimeout)
		defer cancel()
		if err := registration.Unregister(unregisterCtx); err != nil && !errors.Is(err, context.Canceled) {
			emit("unregister_failed", 0)
			return fmt.Errorf("unregister on shutdown: %w", err)
		}
		emit("unregistered", 0)
	}
	return ctx.Err()
}

func wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
