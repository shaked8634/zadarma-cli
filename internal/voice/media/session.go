package media

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtp"
	"github.com/zadarma/zadarma-cli/internal/voice"
	"github.com/zaf/g711"
)

const (
	RTPClockRate         = 8000
	RTPFrameSamples      = RTPClockRate * voice.FrameDurationMS / 1000
	RTPFrameBytes        = RTPFrameSamples
	DefaultReceiveBuffer = 50
	maxRTPPacketSize     = 1500
)

// Config binds a local UDP socket to BindAddress but sends RTP to RemoteAddr.
// Codec must be the result of SDP negotiation. Initial RTP fields are exposed
// for deterministic tests when DeterministicState is true; normal sessions
// randomize sequence, timestamp, and SSRC state.
type Config struct {
	BindAddress        *net.UDPAddr
	RemoteAddr         *net.UDPAddr
	Codec              Codec
	InitialSequence    uint16
	InitialTimestamp   uint32
	SSRC               uint32
	ReceiveBuffer      int
	DeterministicState bool
}

// Stats reports packet outcomes for health checks without retaining audio.
type Stats struct {
	SentPackets      uint64 `json:"sent_packets"`
	ReceivedPackets  uint64 `json:"received_packets"`
	MalformedPackets uint64 `json:"malformed_packets"`
	LatePackets      uint64 `json:"late_packets"`
	DroppedPackets   uint64 `json:"dropped_packets"`
	RejectedSources  uint64 `json:"rejected_sources"`
}

// Session adapts one RTP socket to the engine's 16 kHz PCM frame contract.
// Receive queue overflow drops the newest packet to avoid adding latency;
// outbound Send waits for 20 ms pacing and honors ctx cancellation.
type Session struct {
	conn       *net.UDPConn
	peerMu     sync.RWMutex
	remote     *net.UDPAddr
	codecMu    sync.RWMutex
	codec      Codec
	frames     chan voice.Frame
	done       chan struct{}
	readerDone chan struct{}
	closeOnce  sync.Once
	sendMu     sync.Mutex
	nextSend   time.Time
	sequence   uint16
	timestamp  uint32
	ssrc       uint32
	lastSeq    uint16
	hasLastSeq bool
	stats      [6]atomic.Uint64
}

// NewSession opens the local RTP socket and starts one bounded receive loop.
func NewSession(cfg Config) (*Session, error) {
	if !validCodec(cfg.Codec) {
		return nil, fmt.Errorf("a negotiated PCMU or PCMA codec is required")
	}
	if cfg.BindAddress == nil {
		cfg.BindAddress = &net.UDPAddr{IP: net.IPv4zero, Port: 0}
	}
	queueSize := cfg.ReceiveBuffer
	if queueSize <= 0 {
		queueSize = DefaultReceiveBuffer
	}
	conn, err := net.ListenUDP("udp", cfg.BindAddress)
	if err != nil {
		return nil, fmt.Errorf("bind RTP socket: %w", err)
	}
	sequence, timestamp, ssrc := cfg.InitialSequence, cfg.InitialTimestamp, cfg.SSRC
	if !cfg.DeterministicState {
		var raw [10]byte
		if _, err := rand.Read(raw[:]); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("generate RTP state: %w", err)
		}
		sequence = binary.BigEndian.Uint16(raw[:2])
		timestamp = binary.BigEndian.Uint32(raw[2:6])
		ssrc = binary.BigEndian.Uint32(raw[6:])
	} else if ssrc == 0 {
		var raw [4]byte
		if _, err := rand.Read(raw[:]); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("generate RTP SSRC: %w", err)
		}
		ssrc = binary.BigEndian.Uint32(raw[:])
	}
	s := &Session{
		conn: conn, remote: nil, codec: cfg.Codec,
		frames: make(chan voice.Frame, queueSize), done: make(chan struct{}),
		readerDone: make(chan struct{}), sequence: sequence,
		timestamp: timestamp, ssrc: ssrc,
	}
	if cfg.RemoteAddr != nil {
		if err := s.SetRemote(cfg.RemoteAddr); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}
	go s.readLoop()
	return s, nil
}

func (s *Session) LocalAddr() *net.UDPAddr { return cloneUDPAddr(s.conn.LocalAddr().(*net.UDPAddr)) }
func (s *Session) Codec() Codec {
	s.codecMu.RLock()
	defer s.codecMu.RUnlock()
	return s.codec
}
func (s *Session) Hangup() <-chan struct{} { return s.done }

// SetNegotiatedCodec updates the codec after SDP answer processing and before
// media starts. It refuses changes once either direction has carried a packet.
func (s *Session) SetNegotiatedCodec(codec Codec) error {
	if !validCodec(codec) {
		return fmt.Errorf("a negotiated PCMU or PCMA codec is required")
	}
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	s.codecMu.Lock()
	defer s.codecMu.Unlock()
	if s.stats[0].Load() != 0 || s.stats[1].Load() != 0 {
		return fmt.Errorf("cannot change codec after RTP media has started")
	}
	s.codec = codec
	return nil
}

// SetRemote applies the RTP address selected from the far-end SDP answer.
func (s *Session) SetRemote(addr *net.UDPAddr) error {
	if addr == nil || addr.IP == nil || addr.Port < 1 || addr.Port > 65535 {
		return fmt.Errorf("a valid remote RTP address is required")
	}
	s.peerMu.Lock()
	s.remote = cloneUDPAddr(addr)
	s.peerMu.Unlock()
	return nil
}

// Receive returns the next decoded frame, a context error, or voice.ErrClosed.
func (s *Session) Receive(ctx context.Context) (voice.Frame, error) {
	var zero voice.Frame
	select {
	case frame := <-s.frames:
		return frame, nil
	case <-s.done:
		return zero, voice.ErrClosed
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

// Send encodes and sends one 20 ms frame, paced at the negotiated 8 kHz RTP clock.
func (s *Session) Send(ctx context.Context, frame voice.Frame) error {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	select {
	case <-s.done:
		return voice.ErrClosed
	default:
	}
	if !s.nextSend.IsZero() {
		wait := time.Until(s.nextSend)
		if wait > 0 {
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				return ctx.Err()
			case <-s.done:
				return voice.ErrClosed
			}
		}
	}
	select {
	case <-s.done:
		return voice.ErrClosed
	default:
	}
	remote := s.remoteAddr()
	if remote == nil {
		return fmt.Errorf("remote RTP address has not been negotiated")
	}
	codec := s.Codec()
	payload := encodeFrame(frame, codec)
	packet := &rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: codec.PayloadType, SequenceNumber: s.sequence, Timestamp: s.timestamp, SSRC: s.ssrc}, Payload: payload}
	data, err := packet.Marshal()
	if err != nil {
		return fmt.Errorf("marshal RTP packet: %w", err)
	}
	if _, err := s.conn.WriteToUDP(data, remote); err != nil {
		select {
		case <-s.done:
			return voice.ErrClosed
		default:
		}
		return fmt.Errorf("write RTP packet: %w", err)
	}
	s.sequence++
	s.timestamp += RTPFrameSamples
	s.stats[0].Add(1)
	s.nextSend = time.Now().Add(voice.FrameDurationMS * time.Millisecond)
	return nil
}

func (s *Session) readLoop() {
	defer close(s.readerDone)
	buf := make([]byte, maxRTPPacketSize)
	for {
		n, source, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-s.done:
				return
			default:
				continue
			}
		}
		remote := s.remoteAddr()
		if !sameUDPAddr(source, remote) {
			s.stats[5].Add(1)
			continue
		}
		var packet rtp.Packet
		if err := packet.Unmarshal(buf[:n]); err != nil {
			s.stats[2].Add(1)
			continue
		}
		s.codecMu.RLock()
		codec := s.codec
		if packet.Version != 2 || packet.PayloadType != codec.PayloadType || len(packet.Payload) != RTPFrameBytes {
			s.codecMu.RUnlock()
			s.stats[2].Add(1)
			continue
		}
		if s.hasLastSeq && int16(packet.SequenceNumber-s.lastSeq) <= 0 {
			s.codecMu.RUnlock()
			s.stats[3].Add(1)
			continue
		}
		s.lastSeq, s.hasLastSeq = packet.SequenceNumber, true
		frame := decodeFrame(packet.Payload, codec)
		select {
		case s.frames <- frame:
			s.stats[1].Add(1)
			s.codecMu.RUnlock()
		case <-s.done:
			s.codecMu.RUnlock()
			return
		default:
			s.stats[4].Add(1)
			s.codecMu.RUnlock()
		}
	}
}

// NotifyRemoteHangup lets the SIP adapter expose BYE/CANCEL to the session consumer.
func (s *Session) NotifyRemoteHangup() { _ = s.Close() }

// Close closes the session and waits for its sole network reader to exit.
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		close(s.done)
		_ = s.conn.Close()
	})
	<-s.readerDone
	return nil
}

func (s *Session) Stats() Stats {
	return Stats{SentPackets: s.stats[0].Load(), ReceivedPackets: s.stats[1].Load(), MalformedPackets: s.stats[2].Load(), LatePackets: s.stats[3].Load(), DroppedPackets: s.stats[4].Load(), RejectedSources: s.stats[5].Load()}
}

func (s *Session) remoteAddr() *net.UDPAddr {
	s.peerMu.RLock()
	defer s.peerMu.RUnlock()
	return cloneUDPAddr(s.remote)
}

func encodeFrame(frame voice.Frame, codec Codec) []byte {
	payload := make([]byte, RTPFrameBytes)
	for i := 0; i < RTPFrameSamples; i++ {
		sample := frame[i*2]
		if strings.EqualFold(codec.Name, "PCMA") {
			payload[i] = g711.EncodeAlawFrame(sample)
		} else {
			payload[i] = g711.EncodeUlawFrame(sample)
		}
	}
	return payload
}

func decodeFrame(payload []byte, codec Codec) voice.Frame {
	var frame voice.Frame
	for i, encoded := range payload {
		var sample int16
		if strings.EqualFold(codec.Name, "PCMA") {
			sample = g711.DecodeAlawFrame(encoded)
		} else {
			sample = g711.DecodeUlawFrame(encoded)
		}
		frame[i*2] = sample
		if i < RTPFrameSamples-1 {
			frame[i*2+1] = int16((int32(sample) + int32(g711Decode(payload[i+1], codec))) / 2)
		} else {
			frame[i*2+1] = sample
		}
	}
	return frame
}

func g711Decode(value byte, codec Codec) int16 {
	if strings.EqualFold(codec.Name, "PCMA") {
		return g711.DecodeAlawFrame(value)
	}
	return g711.DecodeUlawFrame(value)
}

func sameUDPAddr(a, b *net.UDPAddr) bool {
	return a != nil && b != nil && a.Port == b.Port && a.IP.Equal(b.IP)
}

func cloneUDPAddr(addr *net.UDPAddr) *net.UDPAddr {
	if addr == nil {
		return nil
	}
	return &net.UDPAddr{IP: append(net.IP(nil), addr.IP...), Port: addr.Port, Zone: addr.Zone}
}
