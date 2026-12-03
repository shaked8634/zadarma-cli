package conversation

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zadarma/zadarma-cli/internal/voice"
)

type testSession struct {
	in   chan voice.Frame
	done chan struct{}
	once sync.Once
	mu   sync.Mutex
	sent []voice.Frame
}

func newSession() *testSession {
	return &testSession{in: make(chan voice.Frame, 32), done: make(chan struct{})}
}
func (s *testSession) Receive(ctx context.Context) (voice.Frame, error) {
	select {
	case f := <-s.in:
		return f, nil
	case <-s.done:
		return voice.Frame{}, voice.ErrClosed
	case <-ctx.Done():
		return voice.Frame{}, ctx.Err()
	}
}
func (s *testSession) Send(ctx context.Context, f voice.Frame) error {
	s.mu.Lock()
	s.sent = append(s.sent, f)
	s.mu.Unlock()
	return ctx.Err()
}
func (s *testSession) Hangup() <-chan struct{} { return s.done }
func (s *testSession) Close() error            { s.once.Do(func() { close(s.done) }); return nil }
func (s *testSession) push(f voice.Frame)      { s.in <- f }
func voiceFrame() voice.Frame {
	var f voice.Frame
	for i := range f {
		f[i] = 1000
	}
	return f
}

type transcriptFunc func(context.Context, []voice.Frame, func(TranscriptEvent)) (string, error)

func (f transcriptFunc) Transcribe(c context.Context, a []voice.Frame, e func(TranscriptEvent)) (string, error) {
	return f(c, a, e)
}

type responderFunc func(context.Context, string) (Action, error)

func (f responderFunc) Respond(c context.Context, s string) (Action, error) { return f(c, s) }

type synthFunc func(context.Context, string) ([]voice.Frame, error)

func (f synthFunc) Synthesize(c context.Context, s string) ([]voice.Frame, error) { return f(c, s) }

func TestCancellationDropsLateResponderOutputAndStartsNewTurn(t *testing.T) {
	s := newSession()
	var transcripts int
	var mu sync.Mutex
	var said []string
	staleCanceled := make(chan struct{})
	responderStarted := make(chan struct{})
	engine, err := New(Config{Transcriber: transcriptFunc(func(context.Context, []voice.Frame, func(TranscriptEvent)) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		transcripts++
		return map[int]string{1: "first", 2: "second"}[transcripts], nil
	}), Responder: responderFunc(func(ctx context.Context, text string) (Action, error) {
		if text == "first" {
			close(responderStarted)
			<-ctx.Done()
			close(staleCanceled)
			return Action{Text: "stale"}, nil
		}
		return Action{Hangup: true}, nil
	}), Synthesizer: synthFunc(func(_ context.Context, text string) ([]voice.Frame, error) {
		mu.Lock()
		said = append(said, text)
		mu.Unlock()
		return nil, nil
	}), SilenceFrames: 1, SilenceThreshold: 500, IdleTimeout: time.Second, MaxDuration: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	go func() { s.push(voiceFrame()); s.push(voice.Frame{}); <-responderStarted; s.push(voiceFrame()) }()
	err = engine.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("Run = %v, want clean hangup action", err)
	}
	select {
	case <-staleCanceled:
	case <-time.After(time.Second):
		t.Fatal("responder was not cancelled")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(said) != 0 {
		t.Fatalf("stale responder speech synthesized: %v", said)
	}
	if transcripts != 2 {
		t.Fatalf("transcript calls = %d, want 2", transcripts)
	}
}

func TestEmptyRecognitionContinuesAndCallStateIsIsolated(t *testing.T) {
	var count int
	var mu sync.Mutex
	for i := 0; i < 2; i++ {
		local := 0
		engine, err := New(Config{Transcriber: transcriptFunc(func(context.Context, []voice.Frame, func(TranscriptEvent)) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			local++
			count++
			if local == 1 {
				return "", nil
			}
			return "hang up", nil
		}), Responder: DeterministicResponder{}, Synthesizer: synthFunc(func(context.Context, string) ([]voice.Frame, error) { return nil, nil }), SilenceFrames: 1, IdleTimeout: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		s := newSession()
		go func() {
			s.push(voiceFrame())
			s.push(voice.Frame{})
			time.Sleep(20 * time.Millisecond)
			s.push(voiceFrame())
			s.push(voice.Frame{})
		}()
		if err := engine.Run(context.Background(), s); err != nil && !errors.Is(err, ErrMediaTimeout) {
			t.Fatalf("call %d: Run=%v", i, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if count != 4 {
		t.Fatalf("transcriber calls = %d, want 4 independent utterances", count)
	}
}

func TestHangupCancelsSynthesis(t *testing.T) {
	s := newSession()
	started := make(chan struct{})
	cancelled := make(chan struct{})
	engine, err := New(Config{Transcriber: transcriptFunc(func(context.Context, []voice.Frame, func(TranscriptEvent)) (string, error) { return "", nil }), Responder: DeterministicResponder{}, Synthesizer: synthFunc(func(ctx context.Context, _ string) ([]voice.Frame, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		return nil, ctx.Err()
	}), Greeting: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- engine.Run(context.Background(), s) }()
	<-started
	_ = s.Close()
	select {
	case err := <-done:
		if !errors.Is(err, voice.ErrClosed) {
			t.Fatalf("Run = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Run did not stop on hangup")
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("synthesis was not cancelled")
	}
}

func TestProviderOutageIsReturnedToCallHandler(t *testing.T) {
	s := newSession()
	s.push(voiceFrame())
	s.push(voice.Frame{})
	engine, err := New(Config{Transcriber: transcriptFunc(func(context.Context, []voice.Frame, func(TranscriptEvent)) (string, error) {
		return "", errors.New("synthetic provider unavailable")
	}), Responder: DeterministicResponder{}, Synthesizer: synthFunc(func(context.Context, string) ([]voice.Frame, error) { return nil, nil }), SilenceFrames: 1, IdleTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	err = engine.Run(context.Background(), s)
	if err == nil || !strings.Contains(err.Error(), "synthetic provider unavailable") {
		t.Fatalf("Run error=%v", err)
	}
}
