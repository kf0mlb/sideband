package media

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestG722EncodeDecodeRoundTripAndPT9(t *testing.T) {
	// Generate 100ms (1600 samples at 16 kHz) of a 1 kHz sine wave so ADPCM step size adapts.
	pcm16 := make([]int16, 1600)
	for i := range pcm16 {
		pcm16[i] = int16(12000 * math.Sin(2*math.Pi*1000*float64(i)/16000.0))
	}
	enc := NewG722Codec()
	encoded := enc.Encode(pcm16)
	if len(encoded) != 800 {
		t.Fatalf("expected 800 G.722 bytes for 1600 16kHz samples, got %d", len(encoded))
	}

	// Verify DecodeAudioPayload(9, ...) returns 800 8kHz samples with non-trivial energy.
	pcm8, ok := DecodeAudioPayload(9, encoded)
	if !ok || len(pcm8) != 800 {
		t.Fatalf("expected 800 8kHz samples from PT=9, got ok=%v len=%d", ok, len(pcm8))
	}
	var energy int64
	for _, s := range pcm8 {
		if s < 0 {
			energy -= int64(s)
		} else {
			energy += int64(s)
		}
	}
	if energy < 100000 {
		t.Fatalf("expected significant decoded G.722 signal energy, got %d", energy)
	}
}

func TestCallRecorderStereoAndCompressedG711(t *testing.T) {
	rec := NewCallRecorder()
	defer rec.Close()
	// 1 second (50 packets * 160 bytes) of PCMU on Leg A and PCMA on Leg B
	pktA := make([]byte, 12+160)
	pktA[0] = 0x80
	pktA[1] = 0x00 // PCMU
	for i := 12; i < len(pktA); i++ {
		pktA[i] = Linear16ToULaw(1000)
	}
	pktB := make([]byte, 12+160)
	pktB[0] = 0x80
	pktB[1] = 0x08 // PCMA
	for i := 12; i < len(pktB); i++ {
		pktB[i] = Linear16ToALaw(-1000)
	}
	for i := 0; i < 50; i++ {
		rec.PushLegA(pktA)
		rec.PushLegB(pktB)
	}

	dir := t.TempDir()
	stereoPath := filepath.Join(dir, "stereo.wav")
	dur, err := rec.SaveStereoWAV(stereoPath)
	if err != nil || dur != 1 {
		t.Fatalf("SaveStereoWAV failed: dur=%d err=%v", dur, err)
	}
	stInfo, _ := os.Stat(stereoPath)
	if stInfo.Size() != 44+8000*4 {
		t.Fatalf("unexpected stereo WAV size: %d", stInfo.Size())
	}

	mulawPath := filepath.Join(dir, "mulaw.wav")
	dur2, err := rec.SaveCompressedG711WAV(mulawPath)
	if err != nil || dur2 != 1 {
		t.Fatalf("SaveCompressedG711WAV failed: dur=%d err=%v", dur2, err)
	}
	muInfo, _ := os.Stat(mulawPath)
	if muInfo.Size() != 44+8000 {
		t.Fatalf("unexpected G.711 WAV size: %d", muInfo.Size())
	}
}
