package media

import (
	"testing"
)

func TestConferenceMixExcludesSelf(t *testing.T) {
	room := NewConferenceRoom("800")
	defer room.cancel()

	var gotA, gotB []byte
	pA := room.Join("A", func(pkt []byte) { gotA = append([]byte(nil), pkt...) })
	pB := room.Join("B", func(pkt []byte) { gotB = append([]byte(nil), pkt...) })

	// A sends a non-silence PCMU tone; B sends silence.
	pktA := make([]byte, 12+160)
	pktA[0] = 0x80
	tone := GenerateBeepPCMU(440, 20)
	copy(pktA[12:], tone[:160])
	pA.PushRTP(pktA)

	pktB := make([]byte, 12+160)
	pktB[0] = 0x80
	for i := 12; i < len(pktB); i++ {
		pktB[i] = Linear16ToULaw(0)
	}
	pB.PushRTP(pktB)

	room.mixOnce()

	if len(gotA) != 172 || len(gotB) != 172 {
		t.Fatalf("expected 172-byte RTP packets, got A=%d B=%d", len(gotA), len(gotB))
	}
	// A should hear only B (silence), while B should hear A's tone.
	if gotA[12] != Linear16ToULaw(0) {
		t.Fatalf("expected A to receive silence (self-echo excluded), got %v", gotA[12])
	}
	if gotB[12] == Linear16ToULaw(0) && gotB[15] == Linear16ToULaw(0) {
		t.Fatalf("expected B to receive A's audio")
	}
}
