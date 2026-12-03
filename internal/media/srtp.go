package media

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/pion/srtp/v3"
)

// SDESKey holds a 16-byte master key + 14-byte master salt (30 bytes total) for AES_CM_128_HMAC_SHA1_80.
type SDESKey struct {
	RawKeySalt []byte // 30 bytes: 16 key + 14 salt
	InlineB64  string
}

// GenerateSDESKey creates a fresh random 30-byte SRTP key+salt pair.
func GenerateSDESKey() (SDESKey, error) {
	buf := make([]byte, 30)
	if _, err := rand.Read(buf); err != nil {
		return SDESKey{}, err
	}
	return SDESKey{
		RawKeySalt: buf,
		InlineB64:  base64.StdEncoding.EncodeToString(buf),
	}, nil
}

// NewSRTPContext creates a pion/srtp/v3 Context from a 30-byte master key+salt.
func NewSRTPContext(keySalt []byte) (*srtp.Context, error) {
	if len(keySalt) < 30 {
		return nil, fmt.Errorf("sdes key+salt too short: %d", len(keySalt))
	}
	return srtp.CreateContext(keySalt[:16], keySalt[16:30], srtp.ProtectionProfileAes128CmHmacSha1_80)
}

// ParseSDESCryptoFromSDP extracts the first AES_CM_128_HMAC_SHA1_80 inline key from an SDP body.
func ParseSDESCryptoFromSDP(sdp []byte) ([]byte, error) {
	for _, raw := range strings.Split(string(sdp), "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "a=crypto:") {
			continue
		}
		idx := strings.Index(line, "inline:")
		if idx < 0 {
			continue
		}
		b64 := strings.TrimSpace(line[idx+len("inline:"):])
		if sp := strings.IndexAny(b64, " \t|;"); sp >= 0 {
			b64 = b64[:sp]
		}
		decoded, err := base64.StdEncoding.DecodeString(b64)
		if err == nil && len(decoded) >= 30 {
			return decoded[:30], nil
		}
	}
	return nil, fmt.Errorf("no SDES inline crypto key found in SDP")
}

// BuildSDESAudioSDP generates an RTP/SAVP SDP with a=crypto:1 AES_CM_128_HMAC_SHA1_80.
func BuildSDESAudioSDP(advertiseIP string, rtpPort int, sessionID int64, codecs []string, inlineB64 string) []byte {
	avp := string(BuildSDPAudioWithCodecs(advertiseIP, rtpPort, sessionID, codecs))
	avp = strings.Replace(avp, "RTP/AVP", "RTP/SAVP", 1)
	avp += fmt.Sprintf("a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:%s\r\n", inlineB64)
	return []byte(avp)
}
