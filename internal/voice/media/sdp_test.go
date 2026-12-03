package media

import (
	"net"
	"strings"
	"testing"
)

func TestBuildAndNegotiateSDPUsesAdvertisedAddressAndExplicitPayloads(t *testing.T) {
	bind := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 40000}
	offer, err := BuildSDP(SDPConfig{BindAddress: bind, AdvertisedIP: net.ParseIP("203.0.113.9"), MediaPort: bind.Port, Codecs: SupportedCodecs()})
	if err != nil {
		t.Fatal(err)
	}
	sdpText := string(offer)
	for _, expected := range []string{"c=IN IP4 203.0.113.9", "m=audio 40000 RTP/AVP 0 8", "a=rtpmap:0 PCMU/8000", "a=rtpmap:8 PCMA/8000", "a=ptime:20", "a=sendrecv"} {
		if !strings.Contains(sdpText, expected) {
			t.Fatalf("offer missing %q:\n%s", expected, sdpText)
		}
	}
	remote := []byte("v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=fixture\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio 43000 RTP/AVP 96 8\r\na=rtpmap:96 opus/48000/2\r\na=rtpmap:8 PCMA/8000\r\na=ptime:20\r\n")
	negotiated, err := NegotiateSDP(remote, SupportedCodecs())
	if err != nil {
		t.Fatal(err)
	}
	if negotiated.Codec != PCMA || negotiated.Codec.PayloadType != 8 || !negotiated.RemoteAddr.IP.Equal(net.ParseIP("127.0.0.1")) || negotiated.RemoteAddr.Port != 43000 {
		t.Fatalf("negotiated=%+v", negotiated)
	}
}

func TestNegotiateSDPRejectsUnsupportedOrOneWayMedia(t *testing.T) {
	for name, input := range map[string]string{
		"unsupported": "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=x\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio 4000 RTP/AVP 111\r\na=rtpmap:111 opus/48000/2\r\n",
		"one-way":     "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=x\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\na=sendonly\r\nm=audio 4000 RTP/AVP 0\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := NegotiateSDP([]byte(input), SupportedCodecs()); err == nil {
				t.Fatal("expected rejected SDP")
			}
		})
	}
}
