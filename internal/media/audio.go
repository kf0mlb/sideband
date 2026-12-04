package media

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand"
	"os"
	"time"
)

// Linear16ToULaw encodes a 16-bit signed linear PCM sample to 8-bit G.711 u-law.
func Linear16ToULaw(sample int16) byte {
	const bias = 0x84
	const clip = 32635

	sign := byte(0)
	pcm := int(sample)
	if pcm < 0 {
		pcm = -pcm
		sign = 0x80
	}
	if pcm > clip {
		pcm = clip
	}
	pcm += bias

	exp := 7
	for expMask := 0x4000; (pcm&expMask) == 0 && exp > 0; exp-- {
		expMask >>= 1
	}
	mantissa := (pcm >> (exp + 3)) & 0x0F
	return ^(sign | byte(exp<<4) | byte(mantissa))
}

// ULawToLinear16 decodes an 8-bit G.711 u-law byte to 16-bit signed linear PCM.
func ULawToLinear16(u byte) int16 {
	u = ^u
	sign := u & 0x80
	exp := (u >> 4) & 0x07
	mantissa := u & 0x0F
	sample := (int(mantissa)<<3 + 0x84) << exp
	sample -= 0x84
	if sign != 0 {
		return int16(-sample)
	}
	return int16(sample)
}

// GenerateBeepPCMU synthesizes an 8kHz G.711 u-law sine tone.
func GenerateBeepPCMU(freqHz float64, durationMs int) []byte {
	totalSamples := (8000 * durationMs) / 1000
	out := make([]byte, totalSamples)
	for i := 0; i < totalSamples; i++ {
		val := math.Sin(2 * math.Pi * freqHz * float64(i) / 8000.0)
		out[i] = Linear16ToULaw(int16(val * 12000))
	}
	return out
}

// LoadWAVAsPCMU reads a standard PCM WAV file and converts it to 8kHz G.711 u-law.
func LoadWAVAsPCMU(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return WAVBytesToPCMU(data)
}

// WAVBytesToPCMU converts standard PCM WAV bytes to 8kHz G.711 u-law.
func WAVBytesToPCMU(data []byte) ([]byte, error) {
	if len(data) < 44 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, fmt.Errorf("not a valid WAV file")
	}

	var sampleRate uint32 = 8000
	var channels uint16 = 1
	var bitsPerSample uint16 = 16
	var pcmData []byte

	pos := 12
	for pos+8 <= len(data) {
		chunkID := string(data[pos : pos+4])
		chunkSize := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		pos += 8
		if pos+chunkSize > len(data) {
			break
		}
		if chunkID == "fmt " && chunkSize >= 16 {
			channels = binary.LittleEndian.Uint16(data[pos+2 : pos+4])
			sampleRate = binary.LittleEndian.Uint32(data[pos+4 : pos+8])
			bitsPerSample = binary.LittleEndian.Uint16(data[pos+14 : pos+16])
		} else if chunkID == "data" {
			pcmData = data[pos : pos+chunkSize]
		}
		pos += chunkSize
	}

	if len(pcmData) == 0 || bitsPerSample != 16 {
		return nil, fmt.Errorf("unsupported WAV format (need 16-bit PCM)")
	}

	frameBytes := int(channels) * 2
	totalFrames := len(pcmData) / frameBytes
	step := int(sampleRate / 8000)
	if step < 1 {
		step = 1
	}

	out := make([]byte, 0, totalFrames/step)
	for i := 0; i < totalFrames; i += step {
		offset := i * frameBytes
		sample := int16(binary.LittleEndian.Uint16(pcmData[offset : offset+2]))
		out = append(out, Linear16ToULaw(sample))
	}
	return out, nil
}

// ParseRFC2833DTMF extracts a DTMF digit from an RTP telephone-event packet (PT=101).
func ParseRFC2833DTMF(pkt []byte) (digit string, endOfEvent bool, ok bool) {
	if len(pkt) < 16 {
		return "", false, false
	}
	pt := pkt[1] & 0x7F
	if pt != 101 {
		return "", false, false
	}
	event := pkt[12]
	end := (pkt[13] & 0x80) != 0
	const digits = "0123456789*#ABCD"
	if int(event) >= len(digits) {
		return "", false, false
	}
	return string(digits[event]), end, true
}

// PlayPCMU streams 8kHz PCMU audio frames in 20ms (160-byte) RTP packets into Leg A.
func (s *RelaySession) PlayPCMU(ctx context.Context, pcmu []byte, loop bool) {
	if len(pcmu) == 0 || s.closed.Load() {
		return
	}
	ssrc := rand.Uint32()
	seq := uint16(rand.Intn(65535))
	ts := rand.Uint32()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	pkt := make([]byte, 12+160)
	pkt[0] = 0x80 // RTP v2
	pkt[1] = 0x00 // PT=0 (PCMU)
	binary.BigEndian.PutUint32(pkt[8:12], ssrc)

	offset := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.closed.Load() {
				return
			}
			if offset >= len(pcmu) {
				if !loop {
					return
				}
				offset = 0
			}
			end := offset + 160
			if end > len(pcmu) {
				copy(pkt[12:], pcmu[offset:])
				for i := len(pcmu) - offset; i < 160; i++ {
					pkt[12+i] = 0xFF // u-law silence
				}
			} else {
				copy(pkt[12:], pcmu[offset:end])
			}
			binary.BigEndian.PutUint16(pkt[2:4], seq)
			binary.BigEndian.PutUint32(pkt[4:8], ts)
			s.forward(true, pkt)
			seq++
			ts += 160
			offset += 160
		}
	}
}
