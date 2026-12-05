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
	_, key, err := ParseSDESCryptoOffer(sdp)
	return key, err
}

// ParseSDESCryptoOffer extracts the tag and 30-byte master key+salt for AES_CM_128_HMAC_SHA1_80 per RFC 4568.
func ParseSDESCryptoOffer(sdp []byte) (tag string, key []byte, err error) {
	for _, raw := range strings.Split(string(sdp), "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "a=crypto:") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "a=crypto:"))
		if len(fields) < 3 {
			continue
		}
		cTag := fields[0]
		suite := fields[1]
		if suite != "AES_CM_128_HMAC_SHA1_80" {
			continue
		}
		for _, param := range fields[2:] {
			if !strings.HasPrefix(param, "inline:") {
				continue
			}
			inlineVal := strings.TrimPrefix(param, "inline:")
			segments := strings.Split(inlineVal, "|")
			b64 := segments[0]
			// RFC 4568 §6.1: Validate optional lifetime / MKI parameters; reject MKI if required since pion/srtp uses MKI=0.
			hasUnsupportedMKI := false
			for _, seg := range segments[1:] {
				if strings.Contains(seg, ":") {
					hasUnsupportedMKI = true
					break
				}
			}
			if hasUnsupportedMKI {
				continue
			}
			decoded, decErr := base64.StdEncoding.DecodeString(b64)
			if decErr == nil && len(decoded) >= 30 {
				return cTag, decoded[:30], nil
			}
		}
	}
	return "", nil, fmt.Errorf("no AES_CM_128_HMAC_SHA1_80 SDES inline crypto key found in SDP")
}

// BuildSDESAudioSDP generates an RTP/SAVP SDP with a=crypto:1 AES_CM_128_HMAC_SHA1_80.
func BuildSDESAudioSDP(advertiseIP string, rtpPort int, sessionID int64, codecs []string, inlineB64 string) []byte {
	return BuildSDESAudioSDPAnswer(advertiseIP, rtpPort, sessionID, codecs, inlineB64, "1", nil)
}

// BuildSDESAudioSDPAnswer generates an RTP/SAVP SDP answer matching the offer and crypto tag.
func BuildSDESAudioSDPAnswer(advertiseIP string, rtpPort int, sessionID int64, codecs []string, inlineB64, cryptoTag string, offer *SDPMediaOffer) []byte {
	if cryptoTag == "" {
		cryptoTag = "1"
	}
	avp := string(BuildSDPAudioAnswer(advertiseIP, rtpPort, sessionID, codecs, offer))
	avp = strings.Replace(avp, "RTP/AVP", "RTP/SAVP", 1)
	avp += fmt.Sprintf("a=crypto:%s AES_CM_128_HMAC_SHA1_80 inline:%s\r\n", cryptoTag, inlineB64)
	return []byte(avp)
}
