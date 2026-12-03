package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/zadarma/zadarma-cli/internal/voice/conversation"
	"github.com/zadarma/zadarma-cli/internal/voice/scripted"
	voicesip "github.com/zadarma/zadarma-cli/internal/voice/sip"
)

// NewVoiceCmd creates the SIP voice service and outbound calling commands.
func NewVoiceCmd(credentials func() (string, string)) *cobra.Command {
	var registrar, listen, advertiseIP, mediaBindIP, greeting string
	var mode, provider, awsRegion, transcribeLanguage, bedrockModel, pollyVoice string
	mode, provider = "scripted", "synthetic"
	var expires time.Duration
	root := &cobra.Command{Use: "voice", Short: "Run local SIP voice services"}
	serve := &cobra.Command{
		Use: "serve", Short: "Register an extension and answer one inbound call at a time",
		Long: "Register a configured SIP extension, play a local PCM WAV greeting, collect a short utterance, and echo it back. This long-running command changes SIP registration state and should not be started twice for the same extension; --dry-run validates and previews without reading the audio file or opening sockets.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if mode != "scripted" && mode != "conversation" {
				return failCmd(cmd, fmt.Errorf("--mode must be scripted or conversation"))
			}
			if provider != "synthetic" && provider != "aws" {
				return failCmd(cmd, fmt.Errorf("--provider must be synthetic or aws"))
			}
			if mode == "scripted" && provider != "synthetic" {
				return failCmd(cmd, fmt.Errorf("--provider applies only with --mode conversation"))
			}
			if mode == "conversation" && provider == "aws" && (awsRegion == "" || transcribeLanguage == "" || bedrockModel == "" || pollyVoice == "") {
				return failCmd(cmd, fmt.Errorf("AWS conversation mode requires --aws-region, --language, --bedrock-model, and --polly-voice"))
			}
			registrarHost, registrarPortText, err := net.SplitHostPort(registrar)
			if err != nil || strings.TrimSpace(registrarHost) == "" {
				return failCmd(cmd, fmt.Errorf("--registrar must be host:port"))
			}
			registrarPort, err := strconv.Atoi(registrarPortText)
			if err != nil || registrarPort < 1 || registrarPort > 65535 {
				return failCmd(cmd, fmt.Errorf("--registrar port must be from 1 to 65535"))
			}
			if _, port, err := net.SplitHostPort(listen); err != nil {
				return failCmd(cmd, fmt.Errorf("--listen must be host:port"))
			} else if err := validatePort(port); err != nil {
				return failCmd(cmd, fmt.Errorf("--listen: %w", err))
			}
			if net.ParseIP(advertiseIP) == nil || net.ParseIP(advertiseIP).To4() == nil {
				return failCmd(cmd, fmt.Errorf("--advertise-ip must be an IPv4 address"))
			}
			if ip := net.ParseIP(mediaBindIP); ip == nil || ip.To4() == nil {
				return failCmd(cmd, fmt.Errorf("--media-bind-ip must be an IPv4 address"))
			}
			if strings.TrimSpace(greeting) == "" || strings.Contains(greeting, "..") {
				return failCmd(cmd, fmt.Errorf("--greeting-wav must be a local PCM WAV path without traversal"))
			}
			if expires < 30*time.Second || expires > 24*time.Hour {
				return failCmd(cmd, fmt.Errorf("--expires must be from 30s to 24h"))
			}
			if dryRun(cmd) {
				payload := map[string]any{"action": "voice serve", "registrar": registrar, "listen": listen, "advertise_ip": advertiseIP, "media_bind_ip": mediaBindIP, "greeting_wav": greeting, "registration_expires_seconds": int(expires.Seconds()), "max_concurrent_calls": 1, "mode": mode, "provider": provider, "aws_region": awsRegion, "network_calls": false, "file_read": false}
				if wantsJSON(cmd) {
					return printPreview(cmd, payload)
				}
				b, _ := json.MarshalIndent(payload, "", "  ")
				_, err := fmt.Fprintln(cmd.OutOrStdout(), string(b))
				return err
			}
			user, password := "", ""
			if credentials != nil {
				user, password = credentials()
			}
			if strings.TrimSpace(user) == "" || password == "" {
				return failCmd(cmd, fmt.Errorf("set ZADARMA_SIP_USER and ZADARMA_SIP_PASSWORD or pass --sip-user and --sip-password"))
			}
			frames, err := scripted.LoadWAV(greeting)
			if err != nil {
				return failCmd(cmd, err)
			}
			regAddr, err := net.ResolveUDPAddr("udp4", registrar)
			if err != nil {
				return failCmd(cmd, fmt.Errorf("resolve registrar: %w", err))
			}
			listenAddr, err := net.ResolveUDPAddr("udp4", listen)
			if err != nil {
				return failCmd(cmd, fmt.Errorf("resolve listen address: %w", err))
			}
			var outputMu sync.Mutex
			writeServeEvent := func(event any) {
				outputMu.Lock()
				defer outputMu.Unlock()
				if wantsJSON(cmd) {
					_ = json.NewEncoder(cmd.OutOrStdout()).Encode(event)
				} else {
					_, _ = fmt.Fprintln(cmd.OutOrStdout(), event)
				}
			}
			inboundCfg := voicesip.InboundConfig{ListenAddress: listenAddr, AdvertisedHost: advertiseIP, SIPUser: user, MediaBindIP: net.ParseIP(mediaBindIP), AutoAnswer: true, Script: scripted.Config{Greeting: frames, MaxFrames: 250, SilenceFrames: 10, SilenceThreshold: 500, IdleTimeout: 10 * time.Second}, OnEvent: func(e voicesip.CallEvent) { writeServeEvent(e) }}
			if mode == "conversation" {
				engine, engineErr := newConversationEngine(cmd.Context(), provider, awsRegion, transcribeLanguage, bedrockModel, pollyVoice, "Hello, you reached the automated assistant. How can I help?")
				if engineErr != nil {
					return failCmd(cmd, engineErr)
				}
				inboundCfg.Conversation = engine
			}
			inbound, err := voicesip.NewInbound(inboundCfg)
			if err != nil {
				return failCmd(cmd, err)
			}
			if err = inbound.Start(cmd.Context()); err != nil {
				return failCmd(cmd, err)
			}
			defer func() { _ = inbound.Close() }()
			writeServeEvent(map[string]any{"type": "service", "state": "listening", "timestamp": time.Now().UTC(), "listen": inbound.LocalAddr().String()})
			registration, err := voicesip.NewRegistrarClient(voicesip.RegistrarConfig{Address: regAddr, Username: user, Password: password, ContactHost: advertiseIP, ContactPort: inbound.LocalAddr().Port})
			if err != nil {
				return failCmd(cmd, err)
			}
			defer func() { _ = registration.Close() }()
			regDone := make(chan error, 1)
			go func() {
				regDone <- voicesip.KeepRegistered(cmd.Context(), registration, voicesip.RegistrationPolicy{Expires: expires, RefreshBefore: 30 * time.Second, RetryMin: time.Second, RetryMax: 30 * time.Second, OnEvent: func(e voicesip.RegistrationEvent) { writeServeEvent(e) }})
			}()
			<-cmd.Context().Done()
			writeServeEvent(map[string]any{"type": "service", "state": "stopping", "timestamp": time.Now().UTC()})
			_ = inbound.Close()
			if err := <-regDone; err != nil && err != context.Canceled {
				return failCmd(cmd, err)
			}
			return nil
		},
	}
	serve.Flags().StringVar(&registrar, "registrar", "", "SIP registrar host:port")
	serve.Flags().StringVar(&listen, "listen", "0.0.0.0:5060", "Local SIP UDP listen address")
	serve.Flags().StringVar(&advertiseIP, "advertise-ip", "", "Publicly reachable IPv4 address advertised in SIP and SDP")
	serve.Flags().StringVar(&mediaBindIP, "media-bind-ip", "0.0.0.0", "Local IPv4 address for RTP sockets")
	serve.Flags().StringVar(&greeting, "greeting-wav", "", "Local mono PCM16 16 kHz WAV greeting (up to 60 seconds)")
	serve.Flags().DurationVar(&expires, "expires", 5*time.Minute, "Requested SIP registration expiry")
	serve.Flags().StringVar(&mode, "mode", "scripted", "Call mode: scripted or conversation")
	serve.Flags().StringVar(&provider, "provider", "synthetic", "Conversation provider: synthetic or aws")
	serve.Flags().StringVar(&awsRegion, "aws-region", "", "Explicit AWS region for conversation providers")
	serve.Flags().StringVar(&transcribeLanguage, "language", "", "AWS Transcribe language, for example en-US")
	serve.Flags().StringVar(&bedrockModel, "bedrock-model", "", "Explicit Bedrock model ID")
	serve.Flags().StringVar(&pollyVoice, "polly-voice", "", "Explicit Polly voice ID")
	serve.Example = "  zadarma-cli voice serve --registrar sip.example.net:5060 --advertise-ip 203.0.113.10 --greeting-wav greeting.wav --dry-run --output json"
	root.AddCommand(serve)

	var serverAddress, destination, callerIP, callMediaIP, callGreeting string
	var deadline time.Duration
	dial := &cobra.Command{
		Use: "dial", Short: "Place one scripted outbound SIP call",
		Long: "Dial one validated destination through a configured SIP server, play a local greeting, and echo a short remote utterance. Live calls may incur charges and are not idempotent. A JSON event stream ends with exactly one terminal event; the call is never automatically retried. --dry-run is offline and opens no sockets.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if mode != "scripted" && mode != "conversation" {
				return failCmd(cmd, fmt.Errorf("--mode must be scripted or conversation"))
			}
			if provider != "synthetic" && provider != "aws" {
				return failCmd(cmd, fmt.Errorf("--provider must be synthetic or aws"))
			}
			if mode == "scripted" && provider != "synthetic" {
				return failCmd(cmd, fmt.Errorf("--provider applies only with --mode conversation"))
			}
			if mode == "conversation" && provider == "aws" && (awsRegion == "" || transcribeLanguage == "" || bedrockModel == "" || pollyVoice == "") {
				return failCmd(cmd, fmt.Errorf("AWS conversation mode requires --aws-region, --language, --bedrock-model, and --polly-voice"))
			}
			dialTo, err := voicesip.NormalizeDestination(destination)
			if err != nil {
				return failCmd(cmd, err)
			}
			host, portText, err := net.SplitHostPort(serverAddress)
			if err != nil || strings.TrimSpace(host) == "" {
				return failCmd(cmd, fmt.Errorf("--server must be host:port"))
			}
			if !validSIPHost(host) {
				return failCmd(cmd, fmt.Errorf("--server host must be an IPv4 address or DNS hostname"))
			}
			port, err := strconv.Atoi(portText)
			if err != nil || port < 1 || port > 65535 {
				return failCmd(cmd, fmt.Errorf("--server port must be from 1 to 65535"))
			}
			if net.ParseIP(callerIP) == nil || net.ParseIP(callerIP).To4() == nil {
				return failCmd(cmd, fmt.Errorf("--advertise-ip must be an IPv4 address"))
			}
			if ip := net.ParseIP(callMediaIP); ip == nil || ip.To4() == nil {
				return failCmd(cmd, fmt.Errorf("--media-bind-ip must be an IPv4 address"))
			}
			if strings.TrimSpace(callGreeting) == "" || strings.Contains(callGreeting, "..") {
				return failCmd(cmd, fmt.Errorf("--greeting-wav must be a local PCM WAV path without traversal"))
			}
			if deadline < time.Second || deadline > 5*time.Minute {
				return failCmd(cmd, fmt.Errorf("--deadline must be from 1s to 5m"))
			}
			if dryRun(cmd) {
				payload := map[string]any{"action": "voice dial", "destination": dialTo, "server": serverAddress, "advertise_ip": callerIP, "media_bind_ip": callMediaIP, "greeting_wav": callGreeting, "deadline_seconds": int(deadline.Seconds()), "billable_intent": true, "auto_redial": false, "mode": mode, "provider": provider, "aws_region": awsRegion, "network_calls": false, "sockets_opened": false, "file_read": false}
				if wantsJSON(cmd) {
					return printPreview(cmd, payload)
				}
				b, _ := json.MarshalIndent(payload, "", "  ")
				_, err := fmt.Fprintln(cmd.OutOrStdout(), string(b))
				return err
			}
			user, password := "", ""
			if credentials != nil {
				user, password = credentials()
			}
			if strings.TrimSpace(user) == "" || password == "" {
				return failCmd(cmd, fmt.Errorf("set ZADARMA_SIP_USER and ZADARMA_SIP_PASSWORD or pass --sip-user and --sip-password"))
			}
			if err := voicesip.ValidateSIPCredentials(user, password); err != nil {
				return failCmd(cmd, err)
			}
			frames, err := scripted.LoadWAV(callGreeting)
			if err != nil {
				return failCmd(cmd, err)
			}
			server, err := net.ResolveUDPAddr("udp4", serverAddress)
			if err != nil {
				return failCmd(cmd, fmt.Errorf("resolve SIP server: %w", err))
			}
			writeEvent := func(event voicesip.DialEvent) {
				if wantsJSON(cmd) {
					_ = json.NewEncoder(cmd.OutOrStdout()).Encode(event)
					return
				}
				if event.Type == "terminal" {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s (%d ms)\n", event.Outcome, event.Destination, event.ElapsedMS)
					return
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s (%d ms)\n", event.State, event.Destination, event.ElapsedMS)
			}
			var engine *conversation.Engine
			if mode == "conversation" {
				engine, err = newConversationEngine(cmd.Context(), provider, awsRegion, transcribeLanguage, bedrockModel, pollyVoice, "Hello, this is an automated assistant calling. Is now a good time?")
				if err != nil {
					return failCmd(cmd, err)
				}
			}
			return failCmd(cmd, voicesip.Dial(cmd.Context(), voicesip.DialConfig{Server: server, Identity: user, Password: password, Destination: dialTo, AdvertiseIP: net.ParseIP(callerIP), MediaBindIP: net.ParseIP(callMediaIP), Deadline: deadline, Script: scripted.Config{Greeting: frames, MaxFrames: 250, SilenceFrames: 10, SilenceThreshold: 500, IdleTimeout: 10 * time.Second}, Conversation: engine, OnEvent: writeEvent}))
		},
	}
	dial.Flags().StringVar(&destination, "to", "", "Destination phone number (normalized before dialing)")
	dial.Flags().StringVar(&serverAddress, "server", "", "SIP outbound server/proxy host:port")
	dial.Flags().StringVar(&callerIP, "advertise-ip", "", "Local advertised IPv4 address for SIP and SDP")
	dial.Flags().StringVar(&callMediaIP, "media-bind-ip", "0.0.0.0", "Local IPv4 address for RTP sockets")
	dial.Flags().StringVar(&callGreeting, "greeting-wav", "", "Local mono PCM16 16 kHz WAV greeting")
	dial.Flags().DurationVar(&deadline, "deadline", 30*time.Second, "Total call setup and script deadline (1s to 5m)")
	dial.Flags().StringVar(&mode, "mode", "scripted", "Call mode: scripted or conversation")
	dial.Flags().StringVar(&provider, "provider", "synthetic", "Conversation provider: synthetic or aws")
	dial.Flags().StringVar(&awsRegion, "aws-region", "", "Explicit AWS region for conversation providers")
	dial.Flags().StringVar(&transcribeLanguage, "language", "", "AWS Transcribe language, for example en-US")
	dial.Flags().StringVar(&bedrockModel, "bedrock-model", "", "Explicit Bedrock model ID")
	dial.Flags().StringVar(&pollyVoice, "polly-voice", "", "Explicit Polly voice ID")
	dial.Example = "  zadarma-cli --output json --dry-run voice dial --to +14155550123 --server sip.example.net:5060 --advertise-ip 203.0.113.10 --greeting-wav ./greeting.wav"
	root.AddCommand(dial)
	return root
}

func newConversationEngine(ctx context.Context, provider, region, language, model, voiceID, greeting string) (*conversation.Engine, error) {
	if provider == "synthetic" {
		return conversation.New(conversation.Config{Transcriber: conversation.SyntheticTranscriber{}, Responder: conversation.DeterministicResponder{}, Synthesizer: conversation.SyntheticSynthesizer{}, Greeting: greeting, MaxFrames: 250, SilenceFrames: 10, IdleTimeout: 10 * time.Second, MaxDuration: 3 * time.Minute})
	}
	t, b, p, err := conversation.LoadAWSClients(ctx, region)
	if err != nil {
		return nil, err
	}
	return conversation.NewAWS(conversation.AWSConfig{Region: region, Language: language, ModelID: model, VoiceID: voiceID, Transcribe: t, Bedrock: b, Polly: p, Greeting: greeting})
}

func validSIPHost(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.To4() != nil
	}
	if host == "" || len(host) > 253 || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}
