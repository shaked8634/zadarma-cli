package scripted

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"

	"github.com/zadarma/zadarma-cli/internal/voice"
)

const maxGreetingBytes = voice.SampleRate * 2 * 60

// LoadWAV loads a local mono PCM16 16 kHz greeting of at most one minute.
func LoadWAV(path string) ([]voice.Frame, error) {
	if strings.TrimSpace(path) == "" || strings.Contains(path, "..") || strings.IndexFunc(path, func(r rune) bool { return r < 0x20 }) >= 0 || hasEncoded(path) {
		return nil, fmt.Errorf("invalid greeting WAV path")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read greeting WAV: %w", err)
	}
	return ParseWAV(data)
}

// ParseWAV parses a standard RIFF/WAVE PCM16 mono 16 kHz file.
func ParseWAV(data []byte) ([]voice.Frame, error) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, fmt.Errorf("greeting is not a RIFF/WAVE file")
	}
	var channels, rate, bits, format uint16
	var pcm []byte
	for offset := 12; offset+8 <= len(data); {
		name := string(data[offset : offset+4])
		size := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		offset += 8
		if size < 0 || size > len(data)-offset {
			return nil, fmt.Errorf("invalid WAV chunk length")
		}
		chunk := data[offset : offset+size]
		switch name {
		case "fmt ":
			if len(chunk) < 16 {
				return nil, fmt.Errorf("invalid WAV format chunk")
			}
			format = binary.LittleEndian.Uint16(chunk[0:2])
			channels = binary.LittleEndian.Uint16(chunk[2:4])
			rate = binary.LittleEndian.Uint16(chunk[4:8])
			bits = binary.LittleEndian.Uint16(chunk[14:16])
		case "data":
			pcm = chunk
		}
		offset += size + (size & 1)
	}
	if format != 1 || channels != 1 || rate != voice.SampleRate || bits != 16 {
		return nil, fmt.Errorf("greeting WAV must be mono PCM16 at 16000 Hz")
	}
	if len(pcm) == 0 || len(pcm) > maxGreetingBytes || len(pcm)%2 != 0 {
		return nil, fmt.Errorf("greeting WAV audio length is invalid or exceeds one minute")
	}
	samples := len(pcm) / 2
	frames := make([]voice.Frame, (samples+voice.FrameSamples-1)/voice.FrameSamples)
	for i := 0; i < samples; i++ {
		frames[i/voice.FrameSamples][i%voice.FrameSamples] = int16(binary.LittleEndian.Uint16(pcm[i*2 : i*2+2]))
	}
	return frames, nil
}

func hasEncoded(v string) bool {
	for i := 0; i+2 < len(v); i++ {
		if v[i] == '%' && isHex(v[i+1]) && isHex(v[i+2]) {
			return true
		}
	}
	return false
}
func isHex(b byte) bool { return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F' }
