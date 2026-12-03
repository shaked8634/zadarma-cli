package sip

import (
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/zadarma/zadarma-cli/internal/voice/media"
)

// CallEvent contains call state and packet counters only; it never includes
// audio, transcripts, credentials, or provider identifiers.
type CallEvent struct {
	Type        string      `json:"type"`
	Direction   string      `json:"direction"`
	LocalCallID string      `json:"local_call_id"`
	State       string      `json:"state,omitempty"`
	Outcome     string      `json:"outcome,omitempty"`
	Timestamp   time.Time   `json:"timestamp"`
	ElapsedMS   int64       `json:"elapsed_ms,omitempty"`
	ActiveCalls int         `json:"active_calls,omitempty"`
	Media       media.Stats `json:"media,omitempty"`
}

func newLocalCallID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return hex.EncodeToString([]byte(time.Now().UTC().Format("20060102150405.000000000")))
}
