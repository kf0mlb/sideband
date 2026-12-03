package media

import (
	"testing"

	"github.com/pion/rtp"
)

func TestSDESKeyAndSRTPRoundTrip(t *testing.T) {
	k, err := GenerateSDESKey()
	if err != nil {
		t.Fatalf("GenerateSDESKey: %v", err)
	}
	sdp := BuildSDESAudioSDP("127.0.0.1", 10000, 12345, []string{"PCMU"}, k.InlineB64)
	parsed, err := ParseSDESCryptoFromSDP(sdp)
	if err != nil {
		t.Fatalf("ParseSDESCryptoFromSDP: %v", err)
	}

	encCtx, err := NewSRTPContext(k.RawKeySalt)
	if err != nil {
		t.Fatalf("NewSRTPContext enc: %v", err)
	}
	decCtx, err := NewSRTPContext(parsed)
	if err != nil {
		t.Fatalf("NewSRTPContext dec: %v", err)
	}

	pkt := &rtp.Packet{
		Header:  rtp.Header{Version: 2, PayloadType: 0, SequenceNumber: 1, Timestamp: 160, SSRC: 999},
		Payload: make([]byte, 160),
	}
	raw, _ := pkt.Marshal()
	cipher, err := encCtx.EncryptRTP(nil, raw, &pkt.Header)
	if err != nil {
		t.Fatalf("EncryptRTP: %v", err)
	}
	plain, err := decCtx.DecryptRTP(nil, cipher, nil)
	if err != nil {
		t.Fatalf("DecryptRTP: %v", err)
	}
	if len(plain) != len(raw) {
		t.Fatalf("expected %d decrypted bytes, got %d", len(raw), len(plain))
	}
}
