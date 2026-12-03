// Package scripted implements a bounded greeting-and-echo call script.
package scripted

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zadarma/zadarma-cli/internal/voice"
)

var ErrNoSpeech = errors.New("no caller audio received")

type Config struct {
	Greeting         []voice.Frame
	MaxFrames        int
	SilenceFrames    int
	SilenceThreshold int32
	IdleTimeout      time.Duration
}

// Run plays the configured prerecorded greeting, captures one bounded utterance,
// and echoes the captured PCM frames. It stores audio only for this call.
func Run(ctx context.Context, session voice.Session, cfg Config) error {
	if session == nil {
		return fmt.Errorf("voice session is required")
	}
	for _, frame := range cfg.Greeting {
		if err := session.Send(ctx, frame); err != nil {
			return fmt.Errorf("send greeting: %w", err)
		}
	}
	maxFrames := cfg.MaxFrames
	if maxFrames <= 0 {
		maxFrames = 250
	}
	silenceFrames := cfg.SilenceFrames
	if silenceFrames <= 0 {
		silenceFrames = 10
	}
	threshold := cfg.SilenceThreshold
	if threshold <= 0 {
		threshold = 500
	}
	idle := cfg.IdleTimeout
	if idle <= 0 {
		idle = 10 * time.Second
	}
	utterance := make([]voice.Frame, 0, maxFrames)
	heard := false
	silence := 0
	for len(utterance) < maxFrames {
		readCtx, cancel := context.WithTimeout(ctx, idle)
		frame, err := session.Receive(readCtx)
		cancel()
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) && !heard {
				return ErrNoSpeech
			}
			if errors.Is(err, context.DeadlineExceeded) && heard {
				break
			}
			return err
		}
		if frameLevel(frame) >= threshold {
			heard = true
			silence = 0
			utterance = append(utterance, frame)
			continue
		}
		if !heard {
			continue
		}
		utterance = append(utterance, frame)
		silence++
		if silence >= silenceFrames {
			break
		}
	}
	if !heard {
		return ErrNoSpeech
	}
	for _, frame := range utterance {
		if err := session.Send(ctx, frame); err != nil {
			return fmt.Errorf("echo caller audio: %w", err)
		}
	}
	return nil
}

func frameLevel(frame voice.Frame) int32 {
	var sum int64
	for _, sample := range frame {
		v := int64(sample)
		if v < 0 {
			v = -v
		}
		sum += v
	}
	return int32(sum / int64(len(frame)))
}
