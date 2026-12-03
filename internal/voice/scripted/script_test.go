package scripted

import (
	"context"
	"encoding/binary"
	"testing"
	"time"

	"github.com/zadarma/zadarma-cli/internal/voice"
)

type memorySession struct {
	in   chan voice.Frame
	out  chan voice.Frame
	done chan struct{}
}

func newMemorySession() *memorySession {
	return &memorySession{in: make(chan voice.Frame, 32), out: make(chan voice.Frame, 32), done: make(chan struct{})}
}
func (s *memorySession) Receive(ctx context.Context) (voice.Frame, error) {
	select {
	case f := <-s.in:
		return f, nil
	case <-ctx.Done():
		return voice.Frame{}, ctx.Err()
	case <-s.done:
		return voice.Frame{}, voice.ErrClosed
	}
}
func (s *memorySession) Send(ctx context.Context, f voice.Frame) error {
	select {
	case s.out <- f:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-s.done:
		return voice.ErrClosed
	}
}
func (s *memorySession) Hangup() <-chan struct{} { return s.done }
func (s *memorySession) Close() error {
	select {
	case <-s.done:
	default:
		close(s.done)
	}
	return nil
}

func TestRunPlaysGreetingAndEchoesBoundedUtterance(t *testing.T) {
	s := newMemorySession()
	var greeting, utterance voice.Frame
	greeting[0] = 1234
	for i := 0; i < voice.FrameSamples; i++ {
		utterance[i] = 12000
	}
	s.in <- utterance
	s.in <- utterance
	s.in <- voice.Frame{}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := Run(ctx, s, Config{Greeting: []voice.Frame{greeting}, SilenceFrames: 1, MaxFrames: 5})
	if err != nil {
		t.Fatal(err)
	}
	if got := <-s.out; got != greeting {
		t.Fatal("greeting frame mismatch")
	}
	if got := <-s.out; got != utterance {
		t.Fatal("first echo frame mismatch")
	}
	if got := <-s.out; got != utterance {
		t.Fatal("second echo frame mismatch")
	}
	if got := <-s.out; got != (voice.Frame{}) {
		t.Fatal("trailing silence frame mismatch")
	}
}

func TestRunReturnsNoSpeechAfterIdleTimeout(t *testing.T) {
	s := newMemorySession()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := Run(ctx, s, Config{IdleTimeout: 20 * time.Millisecond})
	if err != ErrNoSpeech {
		t.Fatalf("err=%v", err)
	}
}

func TestParseWAVRequiresMonoPCM16At16kAndPadsLastFrame(t *testing.T) {
	data := make([]byte, 44+voice.FrameSamples*2+2)
	copy(data, "RIFF")
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(data)-8))
	copy(data[8:12], "WAVE")
	copy(data[12:16], "fmt ")
	binary.LittleEndian.PutUint32(data[16:20], 16)
	binary.LittleEndian.PutUint16(data[20:22], 1)
	binary.LittleEndian.PutUint16(data[22:24], 1)
	binary.LittleEndian.PutUint32(data[24:28], voice.SampleRate)
	binary.LittleEndian.PutUint32(data[28:32], voice.SampleRate*2)
	binary.LittleEndian.PutUint16(data[32:34], 2)
	binary.LittleEndian.PutUint16(data[34:36], 16)
	copy(data[36:40], "data")
	binary.LittleEndian.PutUint32(data[40:44], uint32(len(data)-44))
	binary.LittleEndian.PutUint16(data[44:], 4321)
	binary.LittleEndian.PutUint16(data[len(data)-2:], 8765)
	frames, err := ParseWAV(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(frames) != 2 || frames[0][0] != 4321 || frames[1][0] != 8765 || frames[1][1] != 0 {
		t.Fatalf("frames=%v", frames)
	}
	data[22] = 2
	if _, err := ParseWAV(data); err == nil {
		t.Fatal("expected stereo WAV rejection")
	}
}
