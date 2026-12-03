// Package conversation contains the bounded, turn-based conversation loop used
// by both inbound and outbound SIP calls. Providers are call-local interfaces.
package conversation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zadarma/zadarma-cli/internal/voice"
)

var ErrMediaTimeout = errors.New("voice media idle timeout")
var ErrDurationLimit = errors.New("voice call duration limit reached")

type TranscriptEvent struct {
	Text  string
	Final bool
}

// Transcriber receives one bounded utterance and may report partial and final text.
type Transcriber interface {
	Transcribe(context.Context, []voice.Frame, func(TranscriptEvent)) (string, error)
}

// Responder can only return speech or end this call; it has no account or dialing tools.
type Responder interface {
	Respond(context.Context, string) (Action, error)
}
type Turn struct {
	Role string
	Text string
}
type ContextualResponder interface {
	RespondWithHistory(context.Context, []Turn, string) (Action, error)
}
type Synthesizer interface {
	Synthesize(context.Context, string) ([]voice.Frame, error)
}
type Action struct {
	Text   string
	Hangup bool
}

type Config struct {
	Transcriber      Transcriber
	Responder        Responder
	Synthesizer      Synthesizer
	Greeting         string
	MaxFrames        int
	SilenceFrames    int
	SilenceThreshold int32
	IdleTimeout      time.Duration
	MaxDuration      time.Duration
	OnTranscript     func(TranscriptEvent)
}

type Engine struct{ cfg Config }
type frameInput struct {
	f   voice.Frame
	err error
}

func New(cfg Config) (*Engine, error) {
	if cfg.Transcriber == nil || cfg.Responder == nil || cfg.Synthesizer == nil {
		return nil, errors.New("transcriber, responder, and synthesizer are required")
	}
	if cfg.MaxFrames <= 0 {
		cfg.MaxFrames = 250
	}
	if cfg.SilenceFrames <= 0 {
		cfg.SilenceFrames = 10
	}
	if cfg.SilenceThreshold <= 0 {
		cfg.SilenceThreshold = 500
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = 10 * time.Second
	}
	if cfg.MaxDuration <= 0 {
		cfg.MaxDuration = 3 * time.Minute
	}
	return &Engine{cfg: cfg}, nil
}

// Run is isolated to one call. Input is read by a single bounded pump so speech
// can interrupt synthesis without concurrent Receive calls.
func (e *Engine) Run(parent context.Context, s voice.Session) error {
	if s == nil {
		return errors.New("voice session is required")
	}
	ctx, cancel := context.WithTimeout(parent, e.cfg.MaxDuration)
	defer cancel()
	frames := make(chan frameInput, 32)
	go func() {
		defer close(frames)
		for {
			f, err := s.Receive(ctx)
			select {
			case frames <- frameInput{f, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	var pending *voice.Frame
	history := make([]Turn, 0, 32)
	speak := func(text string) error {
		out, err := e.synthesize(ctx, frames, s.Hangup(), &pending, text)
		if err != nil {
			return err
		}
		for _, f := range out {
			select {
			case in, ok := <-frames:
				if !ok {
					return ctx.Err()
				}
				if in.err != nil {
					return in.err
				}
				if level(in.f) >= e.cfg.SilenceThreshold { // The caller interrupted; retain this frame for the next capture.
					copyFrame := in.f
					pending = &copyFrame
					return errInterrupted
				} else { // silence during TTS is discarded
				}
			case <-s.Hangup():
				return voice.ErrClosed
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
			if err := s.Send(ctx, f); err != nil {
				return err
			}
		}
		return nil
	}
	if err := speak(e.cfg.Greeting); err != nil && !errors.Is(err, errInterrupted) {
		return fmt.Errorf("play greeting: %w", err)
	}
	for {
		utterance, err := e.capture(ctx, frames, &pending)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				if ctx.Err() != nil {
					return ErrDurationLimit
				}
				return ErrMediaTimeout
			}
			return err
		}
		text, err := e.transcribe(ctx, frames, s.Hangup(), &pending, utterance)
		if errors.Is(err, errInterrupted) {
			continue
		}
		if err != nil {
			return fmt.Errorf("transcribe: %w", err)
		}
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		action, err := e.respond(ctx, frames, s.Hangup(), &pending, text, history)
		if errors.Is(err, errInterrupted) {
			continue
		}
		if err != nil {
			return fmt.Errorf("respond: %w", err)
		}
		if action.Hangup {
			return nil
		}
		history = append(history, Turn{Role: "user", Text: text}, Turn{Role: "assistant", Text: action.Text})
		if len(history) > 32 {
			history = append([]Turn(nil), history[len(history)-32:]...)
		}
		if err := speak(action.Text); err != nil && !errors.Is(err, errInterrupted) {
			return fmt.Errorf("play response: %w", err)
		}
	}
}

var errInterrupted = errors.New("caller interrupted playback")

func (e *Engine) capture(ctx context.Context, frames <-chan frameInput, pending **voice.Frame) ([]voice.Frame, error) {
	utterance := make([]voice.Frame, 0, e.cfg.MaxFrames)
	heard := false
	silence := 0
	for len(utterance) < e.cfg.MaxFrames {
		var in frameInput
		if *pending != nil {
			in.f = **pending
			*pending = nil
		} else {
			readCtx, cancel := context.WithTimeout(ctx, e.cfg.IdleTimeout)
			select {
			case got, ok := <-frames:
				if !ok {
					cancel()
					return nil, voice.ErrClosed
				}
				in = got
			case <-readCtx.Done():
				err := readCtx.Err()
				cancel()
				if errors.Is(err, context.DeadlineExceeded) {
					if !heard {
						return nil, err
					}
					return utterance, nil
				}
				return nil, err
			case <-ctx.Done():
				cancel()
				return nil, ctx.Err()
			}
			cancel()
		}
		if in.err != nil {
			return nil, in.err
		}
		if level(in.f) >= e.cfg.SilenceThreshold {
			heard = true
			silence = 0
			utterance = append(utterance, in.f)
			continue
		}
		if !heard {
			continue
		}
		utterance = append(utterance, in.f)
		silence++
		if silence >= e.cfg.SilenceFrames {
			return utterance, nil
		}
	}
	if !heard {
		return nil, context.DeadlineExceeded
	}
	return utterance, nil
}

func (e *Engine) synthesize(ctx context.Context, frames <-chan frameInput, hangup <-chan struct{}, pending **voice.Frame, text string) ([]voice.Frame, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		frames []voice.Frame
		err    error
	}
	done := make(chan result, 1)
	go func() { f, err := e.cfg.Synthesizer.Synthesize(child, text); done <- result{f, err} }()
	for {
		select {
		case r := <-done:
			return r.frames, r.err
		case in, ok := <-frames:
			if !ok {
				return nil, voice.ErrClosed
			}
			if in.err != nil {
				return nil, in.err
			}
			if level(in.f) >= e.cfg.SilenceThreshold {
				copyFrame := in.f
				*pending = &copyFrame
				cancel()
				return nil, errInterrupted
			}
		case <-hangup:
			return nil, voice.ErrClosed
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (e *Engine) transcribe(ctx context.Context, frames <-chan frameInput, hangup <-chan struct{}, pending **voice.Frame, audio []voice.Frame) (string, error) {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		text string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		text, err := e.cfg.Transcriber.Transcribe(child, audio, e.cfg.OnTranscript)
		done <- result{text, err}
	}()
	for {
		select {
		case r := <-done:
			return r.text, r.err
		case in, ok := <-frames:
			if !ok {
				return "", voice.ErrClosed
			}
			if in.err != nil {
				return "", in.err
			}
			if level(in.f) >= e.cfg.SilenceThreshold {
				copyFrame := in.f
				*pending = &copyFrame
				cancel()
				return "", errInterrupted
			}
		case <-hangup:
			return "", voice.ErrClosed
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

func (e *Engine) respond(ctx context.Context, frames <-chan frameInput, hangup <-chan struct{}, pending **voice.Frame, text string, history []Turn) (Action, error) {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		action Action
		err    error
	}
	done := make(chan result, 1)
	go func() {
		var a Action
		var err error
		if contextual, ok := e.cfg.Responder.(ContextualResponder); ok {
			a, err = contextual.RespondWithHistory(child, history, text)
		} else {
			a, err = e.cfg.Responder.Respond(child, text)
		}
		done <- result{a, err}
	}()
	for {
		select {
		case r := <-done:
			return r.action, r.err
		case in, ok := <-frames:
			if !ok {
				return Action{}, voice.ErrClosed
			}
			if in.err != nil {
				return Action{}, in.err
			}
			if level(in.f) >= e.cfg.SilenceThreshold {
				copyFrame := in.f
				*pending = &copyFrame
				cancel()
				return Action{}, errInterrupted
			}
		case <-hangup:
			return Action{}, voice.ErrClosed
		case <-ctx.Done():
			return Action{}, ctx.Err()
		}
	}
}

func level(f voice.Frame) int32 {
	var sum int64
	for _, v := range f {
		n := int64(v)
		if n < 0 {
			n = -n
		}
		sum += n
	}
	return int32(sum / int64(len(f)))
}

// DeterministicResponder is suitable for offline operation and CI fixtures.
type DeterministicResponder struct{}

func (DeterministicResponder) Respond(_ context.Context, text string) (Action, error) {
	if strings.TrimSpace(text) == "goodbye" || strings.TrimSpace(text) == "hang up" {
		return Action{Hangup: true}, nil
	}
	return Action{Text: "You said: " + text}, nil
}

// SyntheticTranscriber and SyntheticSynthesizer are deterministic offline
// fixtures; they never construct a client or open a network connection.
type SyntheticTranscriber struct{ Text string }

func (s SyntheticTranscriber) Transcribe(_ context.Context, _ []voice.Frame, emit func(TranscriptEvent)) (string, error) {
	text := s.Text
	if text == "" {
		text = "hello"
	}
	if emit != nil {
		emit(TranscriptEvent{Text: text})
		emit(TranscriptEvent{Text: text, Final: true})
	}
	return text, nil
}

type SyntheticSynthesizer struct{ Frames int }

func (s SyntheticSynthesizer) Synthesize(ctx context.Context, _ string) ([]voice.Frame, error) {
	n := s.Frames
	if n <= 0 {
		n = 5
	}
	out := make([]voice.Frame, n)
	for i := range out {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for j := range out[i] {
			out[i][j] = int16((i + j) % 2 * 200)
		}
	}
	return out, nil
}
