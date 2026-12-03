// Package voice defines the audio boundary shared by SIP calls and future
// conversation engines. Frames are owned values and never alias a media buffer.
package voice

import (
	"context"
	"errors"
)

const (
	SampleRate      = 16000
	FrameDurationMS = 20
	FrameSamples    = SampleRate * FrameDurationMS / 1000
)

var (
	ErrClosed       = errors.New("voice session closed")
	ErrInvalidFrame = errors.New("voice frame must contain exactly 320 PCM16 samples")
)

// Frame is one 20 ms, mono, little endian PCM16 audio frame at 16 kHz.
// It is stored as samples so callers cannot retain or mutate an RTP buffer.
type Frame [FrameSamples]int16

// Session is the direction-neutral media contract consumed by call handlers.
// Receive is bounded by the adapter's queue; Send blocks for pacing and honors
// context cancellation. Closing a remote SIP dialog closes Hangup and unblocks
// pending operations; Close is idempotent.
type Session interface {
	Receive(context.Context) (Frame, error)
	Send(context.Context, Frame) error
	Hangup() <-chan struct{}
	Close() error
}
