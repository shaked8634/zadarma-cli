// Package media provides a bounded G.711 RTP adapter for voice.Session.
package media

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/pion/sdp/v3"
)

// Codec identifies one negotiated 8 kHz mono G.711 payload.
type Codec struct {
	Name        string
	PayloadType uint8
	ClockRate   uint32
}

var (
	PCMU = Codec{Name: "PCMU", PayloadType: 0, ClockRate: 8000}
	PCMA = Codec{Name: "PCMA", PayloadType: 8, ClockRate: 8000}
)

// SupportedCodecs returns the locally supported codecs in preference order.
func SupportedCodecs() []Codec { return []Codec{PCMU, PCMA} }

// SDPConfig keeps the socket's bound address separate from the media address
// advertised to the remote peer (for example, behind a NAT).
type SDPConfig struct {
	BindAddress  *net.UDPAddr
	AdvertisedIP net.IP
	MediaPort    int
	Codecs       []Codec
}

// BuildSDP creates a full-duplex RTP/AVP offer with an explicit codec list.
func BuildSDP(cfg SDPConfig) ([]byte, error) {
	if cfg.BindAddress == nil || cfg.MediaPort < 1 || cfg.MediaPort > 65535 || cfg.BindAddress.Port != cfg.MediaPort {
		return nil, fmt.Errorf("media port must be valid and match the bound RTP address")
	}
	if cfg.AdvertisedIP == nil || cfg.AdvertisedIP.To4() == nil {
		return nil, fmt.Errorf("advertised media address must be an IPv4 address")
	}
	if len(cfg.Codecs) == 0 {
		return nil, fmt.Errorf("at least one supported codec is required")
	}
	formats := make([]string, 0, len(cfg.Codecs))
	attrs := make([]sdp.Attribute, 0, len(cfg.Codecs)+2)
	seen := make(map[uint8]struct{})
	for _, codec := range cfg.Codecs {
		if !validCodec(codec) {
			return nil, fmt.Errorf("unsupported codec %q/%d at payload %d", codec.Name, codec.ClockRate, codec.PayloadType)
		}
		if _, exists := seen[codec.PayloadType]; exists {
			return nil, fmt.Errorf("duplicate RTP payload type %d", codec.PayloadType)
		}
		seen[codec.PayloadType] = struct{}{}
		formats = append(formats, strconv.Itoa(int(codec.PayloadType)))
		attrs = append(attrs, sdp.Attribute{Key: "rtpmap", Value: fmt.Sprintf("%d %s/%d", codec.PayloadType, strings.ToUpper(codec.Name), codec.ClockRate)})
	}
	attrs = append(attrs, sdp.Attribute{Key: "sendrecv"}, sdp.Attribute{Key: "ptime", Value: "20"})
	ip := cfg.AdvertisedIP.To4().String()
	sess := sdp.SessionDescription{
		Version:               0,
		Origin:                sdp.Origin{Username: "zadarma-cli", SessionID: uint64(time.Now().UnixNano()), SessionVersion: 1, NetworkType: "IN", AddressType: "IP4", UnicastAddress: ip},
		SessionName:           "zadarma-cli",
		ConnectionInformation: &sdp.ConnectionInformation{NetworkType: "IN", AddressType: "IP4", Address: &sdp.Address{Address: ip}},
		TimeDescriptions:      []sdp.TimeDescription{{Timing: sdp.Timing{StartTime: 0, StopTime: 0}}},
		MediaDescriptions: []*sdp.MediaDescription{{
			MediaName:  sdp.MediaName{Media: "audio", Port: sdp.RangedPort{Value: cfg.MediaPort}, Protos: []string{"RTP", "AVP"}, Formats: formats},
			Attributes: attrs,
		}},
	}
	return sess.Marshal()
}

// NegotiatedMedia is the remote RTP address and the mutually supported codec.
type NegotiatedMedia struct {
	RemoteAddr *net.UDPAddr
	Codec      Codec
}

// NegotiateSDP selects the first mutually supported G.711 audio payload in the
// remote SDP's order. It rejects one-way streams and unsupported transports.
func NegotiateSDP(remoteSDP []byte, localCodecs []Codec) (NegotiatedMedia, error) {
	var sess sdp.SessionDescription
	if err := sess.Unmarshal(remoteSDP); err != nil {
		return NegotiatedMedia{}, fmt.Errorf("parse remote SDP: %w", err)
	}
	for _, md := range sess.MediaDescriptions {
		if !strings.EqualFold(md.MediaName.Media, "audio") {
			continue
		}
		if md.MediaName.Port.Value <= 0 || md.MediaName.Port.Value > 65535 {
			return NegotiatedMedia{}, fmt.Errorf("SDP audio media has an invalid port")
		}
		if len(md.MediaName.Protos) < 2 || !strings.EqualFold(md.MediaName.Protos[0], "RTP") || !strings.EqualFold(md.MediaName.Protos[1], "AVP") {
			return NegotiatedMedia{}, fmt.Errorf("unsupported SDP audio transport")
		}
		if direction, ok := md.Attribute("sendonly"); ok || direction == "" && hasAttribute(sess.Attributes, "sendonly") {
			return NegotiatedMedia{}, fmt.Errorf("SDP audio is send-only")
		}
		if direction, ok := md.Attribute("recvonly"); ok || direction == "" && hasAttribute(sess.Attributes, "recvonly") {
			return NegotiatedMedia{}, fmt.Errorf("SDP audio is receive-only")
		}
		if direction, ok := md.Attribute("inactive"); ok || direction == "" && hasAttribute(sess.Attributes, "inactive") {
			return NegotiatedMedia{}, fmt.Errorf("SDP audio is inactive")
		}
		ip, err := mediaIP(md, &sess)
		if err != nil {
			return NegotiatedMedia{}, err
		}
		mapping := make(map[uint8]Codec)
		for _, attr := range md.Attributes {
			if attr.Key != "rtpmap" {
				continue
			}
			codec, ok := parseRTPMap(attr.Value)
			if ok {
				mapping[codec.PayloadType] = codec
			}
		}
		for _, format := range md.MediaName.Formats {
			ptNum, err := strconv.Atoi(format)
			if err != nil || ptNum < 0 || ptNum > 127 {
				continue
			}
			pt := uint8(ptNum)
			remote, ok := mapping[pt]
			if !ok {
				switch pt {
				case 0:
					remote = PCMU
				case 8:
					remote = PCMA
				default:
					continue
				}
				remote.PayloadType = pt
			}
			for _, local := range localCodecs {
				if sameEncoding(remote, local) {
					return NegotiatedMedia{RemoteAddr: &net.UDPAddr{IP: ip, Port: md.MediaName.Port.Value}, Codec: Codec{Name: strings.ToUpper(local.Name), PayloadType: pt, ClockRate: 8000}}, nil
				}
			}
		}
		return NegotiatedMedia{}, fmt.Errorf("SDP audio has no supported PCMU or PCMA payload")
	}
	return NegotiatedMedia{}, fmt.Errorf("SDP contains no audio media")
}

func parseRTPMap(value string) (Codec, bool) {
	fields := strings.Fields(value)
	if len(fields) != 2 {
		return Codec{}, false
	}
	pt, err := strconv.Atoi(fields[0])
	if err != nil || pt < 0 || pt > 127 {
		return Codec{}, false
	}
	parts := strings.Split(strings.ToUpper(fields[1]), "/")
	if len(parts) < 2 {
		return Codec{}, false
	}
	rate, err := strconv.Atoi(parts[1])
	if err != nil || rate != 8000 || len(parts) == 3 && parts[2] != "1" || len(parts) > 3 {
		return Codec{}, false
	}
	codec := Codec{Name: parts[0], PayloadType: uint8(pt), ClockRate: uint32(rate)}
	return codec, validCodec(codec)
}

func validCodec(c Codec) bool {
	return c.ClockRate == 8000 && (strings.EqualFold(c.Name, "PCMU") || strings.EqualFold(c.Name, "PCMA")) && c.PayloadType < 128
}

func sameEncoding(a, b Codec) bool {
	return validCodec(a) && validCodec(b) && strings.EqualFold(a.Name, b.Name) && a.ClockRate == b.ClockRate
}

func hasAttribute(attrs []sdp.Attribute, name string) bool {
	for _, attr := range attrs {
		if strings.EqualFold(attr.Key, name) {
			return true
		}
	}
	return false
}

func mediaIP(md *sdp.MediaDescription, sess *sdp.SessionDescription) (net.IP, error) {
	var address *sdp.Address
	if md.ConnectionInformation != nil {
		address = md.ConnectionInformation.Address
	} else if sess.ConnectionInformation != nil {
		address = sess.ConnectionInformation.Address
	}
	if address == nil {
		return nil, fmt.Errorf("SDP audio has no connection address")
	}
	ip := net.ParseIP(address.Address)
	if ip == nil {
		return nil, fmt.Errorf("SDP audio has an invalid connection address")
	}
	return ip, nil
}
