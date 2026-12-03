package media

import (
	"context"
	"math"
	"net"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/zadarma/zadarma-cli/internal/voice"
)

func TestLoopbackPeersExchangeBothToneDirections(t *testing.T) {
	for _, codec := range []Codec{PCMU, PCMA} {
		t.Run(codec.Name, func(t *testing.T) {
			a, err := NewSession(Config{BindAddress: &net.UDPAddr{IP: net.ParseIP("127.0.0.1")}, Codec: codec})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = a.Close() }()
			b, err := NewSession(Config{BindAddress: &net.UDPAddr{IP: net.ParseIP("127.0.0.1")}, Codec: codec})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = b.Close() }()
			aOffer, err := BuildSDP(SDPConfig{BindAddress: a.LocalAddr(), AdvertisedIP: net.ParseIP("127.0.0.1"), MediaPort: a.LocalAddr().Port, Codecs: []Codec{codec}})
			if err != nil {
				t.Fatal(err)
			}
			bOffer, err := BuildSDP(SDPConfig{BindAddress: b.LocalAddr(), AdvertisedIP: net.ParseIP("127.0.0.1"), MediaPort: b.LocalAddr().Port, Codecs: []Codec{codec}})
			if err != nil {
				t.Fatal(err)
			}
			toB, err := NegotiateSDP(bOffer, []Codec{codec})
			if err != nil {
				t.Fatal(err)
			}
			toA, err := NegotiateSDP(aOffer, []Codec{codec})
			if err != nil {
				t.Fatal(err)
			}
			if err = a.SetRemote(toB.RemoteAddr); err != nil {
				t.Fatal(err)
			}
			if err = b.SetRemote(toA.RemoteAddr); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			sentAt := time.Now()
			sendTone(t, ctx, a, 440, 0)
			outboundDuration := time.Since(sentAt)
			fromA := receiveFrames(t, ctx, b, 5)
			if hz := estimateFrequency(fromA); math.Abs(hz-440) > 55 {
				t.Fatalf("A to B dominant tone = %.1f Hz; want 440 Hz", hz)
			}
			sentAt = time.Now()
			sendTone(t, ctx, b, 660, 0)
			reverseDuration := time.Since(sentAt)
			fromB := receiveFrames(t, ctx, a, 5)
			if hz := estimateFrequency(fromB); math.Abs(hz-660) > 75 {
				t.Fatalf("B to A dominant tone = %.1f Hz; want 660 Hz", hz)
			}
			for direction, duration := range map[string]time.Duration{"A-to-B": outboundDuration, "B-to-A": reverseDuration} {
				if duration < 60*time.Millisecond || duration > 500*time.Millisecond {
					t.Errorf("%s paced send duration=%s, want roughly 80 ms for 5 x 20 ms frames", direction, duration)
				}
			}
			if as, bs := a.Stats(), b.Stats(); as.SentPackets != 5 || as.ReceivedPackets != 5 || bs.SentPackets != 5 || bs.ReceivedPackets != 5 {
				t.Fatalf("packet counts A=%+v B=%+v", as, bs)
			}
			t.Logf("codec=%s packet_counts=5/5 each duration_A_to_B=%s duration_B_to_A=%s recovered_tones=%.1fHz/%.1fHz", codec.Name, outboundDuration, reverseDuration, estimateFrequency(fromA), estimateFrequency(fromB))
		})
	}
}

func TestOutboundSequenceWrapTimestampAndPacing(t *testing.T) {
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = peer.Close() }()
	_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	s, err := NewSession(Config{BindAddress: &net.UDPAddr{IP: net.ParseIP("127.0.0.1")}, RemoteAddr: peer.LocalAddr().(*net.UDPAddr), Codec: PCMU, InitialSequence: 65534, InitialTimestamp: math.MaxUint32 - 100, SSRC: 1, DeterministicState: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	frame := tone(440, 0)
	type captured struct {
		seq       uint16
		timestamp uint32
		at        time.Time
	}
	packets := make(chan captured, 4)
	readerDone := make(chan error, 1)
	go func() {
		buf := make([]byte, 1500)
		for i := 0; i < 4; i++ {
			n, _, readErr := peer.ReadFromUDP(buf)
			if readErr != nil {
				readerDone <- readErr
				return
			}
			var packet rtp.Packet
			if unmarshalErr := packet.Unmarshal(buf[:n]); unmarshalErr != nil {
				readerDone <- unmarshalErr
				return
			}
			packets <- captured{seq: packet.SequenceNumber, timestamp: packet.Timestamp, at: time.Now()}
		}
		readerDone <- nil
	}()
	sendStarted := time.Now()
	for i := 0; i < 4; i++ {
		if err := s.Send(ctx, frame); err != nil {
			t.Fatal(err)
		}
	}
	var got []captured
	for i := 0; i < 4; i++ {
		got = append(got, <-packets)
	}
	if err := <-readerDone; err != nil {
		t.Fatal(err)
	}
	wantSeq := []uint16{65534, 65535, 0, 1}
	for i := range wantSeq {
		if got[i].seq != wantSeq[i] {
			t.Fatalf("sequence packet[%d]=%d want=%d", i, got[i].seq, wantSeq[i])
		}
		if i > 0 && got[i].timestamp-got[i-1].timestamp != RTPFrameSamples {
			t.Fatalf("timestamps=%v", got)
		}
	}
	duration := time.Since(sendStarted)
	wireDuration := got[3].at.Sub(got[0].at)
	if duration < 45*time.Millisecond || duration > 300*time.Millisecond || wireDuration < 40*time.Millisecond || wireDuration > 300*time.Millisecond {
		t.Fatalf("four packets duration=%s; want approximately 60 ms", duration)
	}
	t.Logf("RTP sequences=65534,65535,0,1 timestamp_increment=%d packets=4 send_duration=%s wire_duration=%s intervals=%s,%s,%s", RTPFrameSamples, duration, wireDuration, got[1].at.Sub(got[0].at), got[2].at.Sub(got[1].at), got[3].at.Sub(got[2].at))
}

func TestNegotiatedCodecIsAppliedBeforeMediaAndFrozenAfterward(t *testing.T) {
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = peer.Close() }()
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	s, err := NewSession(Config{BindAddress: &net.UDPAddr{IP: net.ParseIP("127.0.0.1")}, RemoteAddr: peer.LocalAddr().(*net.UDPAddr), Codec: PCMU})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.SetNegotiatedCodec(PCMA); err != nil {
		t.Fatal(err)
	}
	if got := s.Codec(); got != PCMA {
		t.Fatalf("codec=%+v want PCMA", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.Send(ctx, tone(440, 0)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1500)
	n, _, err := peer.ReadFromUDP(buf)
	if err != nil {
		t.Fatal(err)
	}
	var packet rtp.Packet
	if err := packet.Unmarshal(buf[:n]); err != nil {
		t.Fatal(err)
	}
	if packet.PayloadType != PCMA.PayloadType {
		t.Fatalf("payload type=%d want=%d", packet.PayloadType, PCMA.PayloadType)
	}
	if err := s.SetNegotiatedCodec(PCMU); err == nil {
		t.Fatal("expected codec change after media to fail")
	}
}

func TestMalformedAndLatePacketsAreDropped(t *testing.T) {
	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sender.Close() }()
	s, err := NewSession(Config{BindAddress: &net.UDPAddr{IP: net.ParseIP("127.0.0.1")}, RemoteAddr: sender.LocalAddr().(*net.UDPAddr), Codec: PCMU})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	packet := func(seq uint16) []byte {
		b, e := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: PCMU.PayloadType, SequenceNumber: seq, Timestamp: uint32(seq) * RTPFrameSamples, SSRC: 5}, Payload: make([]byte, RTPFrameBytes)}).Marshal()
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	for _, raw := range [][]byte{packet(10), packet(9), {0x80}} {
		if _, err := sender.WriteToUDP(raw, s.LocalAddr()); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := s.Receive(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		stats := s.Stats()
		if stats.LatePackets == 1 && stats.MalformedPackets == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	stats := s.Stats()
	if stats.ReceivedPackets != 1 || stats.LatePackets != 1 || stats.MalformedPackets != 1 {
		t.Fatalf("stats=%+v", stats)
	}
}

func TestReceiveBackpressureDropsNewestWithoutGrowingLatency(t *testing.T) {
	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sender.Close() }()
	s, err := NewSession(Config{BindAddress: &net.UDPAddr{IP: net.ParseIP("127.0.0.1")}, RemoteAddr: sender.LocalAddr().(*net.UDPAddr), Codec: PCMU, ReceiveBuffer: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	for seq := uint16(1); seq <= 3; seq++ {
		packet, err := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: PCMU.PayloadType, SequenceNumber: seq, Timestamp: uint32(seq) * RTPFrameSamples, SSRC: 8}, Payload: make([]byte, RTPFrameBytes)}).Marshal()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sender.WriteToUDP(packet, s.LocalAddr()); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		stats := s.Stats()
		if stats.ReceivedPackets+stats.DroppedPackets == 3 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if stats := s.Stats(); stats.ReceivedPackets != 1 || stats.DroppedPackets != 2 {
		t.Fatalf("backpressure stats=%+v", stats)
	}
}

func TestCloseIsIdempotentAndUnblocksSession(t *testing.T) {
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = peer.Close() }()
	s, err := NewSession(Config{BindAddress: &net.UDPAddr{IP: net.ParseIP("127.0.0.1")}, RemoteAddr: peer.LocalAddr().(*net.UDPAddr), Codec: PCMU})
	if err != nil {
		t.Fatal(err)
	}
	local := s.LocalAddr()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.Hangup():
	default:
		t.Fatal("hangup was not signaled")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := s.Receive(ctx); err != voice.ErrClosed {
		t.Fatalf("Receive err=%v", err)
	}
	if err := s.Send(ctx, voice.Frame{}); err != voice.ErrClosed {
		t.Fatalf("Send err=%v", err)
	}
	rebound, err := net.ListenUDP("udp4", local)
	if err != nil {
		t.Fatalf("RTP socket still bound after Close: %v", err)
	}
	_ = rebound.Close()
}

func sendTone(t *testing.T, ctx context.Context, s *Session, hz float64, frameOffset int) {
	t.Helper()
	for i := 0; i < 5; i++ {
		if err := s.Send(ctx, tone(hz, frameOffset+i)); err != nil {
			t.Fatal(err)
		}
	}
}
func tone(hz float64, frameIndex int) voice.Frame {
	var frame voice.Frame
	for i := range frame {
		sample := int(frameIndex*voice.FrameSamples + i)
		frame[i] = int16(12000 * math.Sin(2*math.Pi*hz*float64(sample)/voice.SampleRate))
	}
	return frame
}
func receiveFrames(t *testing.T, ctx context.Context, s *Session, count int) []voice.Frame {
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
func estimateFrequency(frames []voice.Frame) float64 {
	crossings := 0
	var previous int16
	for fi, frame := range frames {
		for i, sample := range frame {
			if fi == 0 && i == 0 {
				previous = sample
				continue
			}
			if sample >= 0 && previous < 0 || sample < 0 && previous >= 0 {
				crossings++
			}
			previous = sample
		}
	}
	seconds := float64(len(frames)*voice.FrameSamples) / voice.SampleRate
	return float64(crossings) / (2 * seconds)
}
