package media

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"sync"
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

// Linear16ToALaw encodes a 16-bit signed linear PCM sample to 8-bit G.711 A-law (ITU-T G.711).
func Linear16ToALaw(sample int16) byte {
	pcm := int(sample)
	mask := byte(0xD5)
	if pcm < 0 {
		pcm = -pcm - 1
		mask = 0x55
	}
	if pcm > 32767 {
		pcm = 32767
	}
	var seg int
	if pcm >= 256 {
		seg = 7
		for val := pcm >> 8; val > 1 && seg > 1; val >>= 1 {
			seg--
		}
		seg = 8 - seg
	}
	var aval byte
	if seg == 0 {
		aval = byte(pcm >> 4)
	} else {
		aval = byte((seg << 4) | ((pcm >> (seg + 3)) & 0x0F))
	}
	return aval ^ mask
}

// ALawToLinear16 decodes an 8-bit G.711 A-law sample to 16-bit signed linear PCM.
func ALawToLinear16(aVal byte) int16 {
	a := aVal ^ 0x55
	t := int(a&0x0F) << 4
	seg := int((a & 0x70) >> 4)
	switch seg {
	case 0:
		t += 8
	case 1:
		t += 0x108
	default:
		t += 0x108
		t <<= uint(seg - 1)
	}
	if (a & 0x80) != 0 {
		return int16(t)
	}
	return int16(-t)
}

// DecodeAudioPayload decodes PCMU (PT=0), PCMA (PT=8), or G722 (PT=9) RTP payload into 8kHz 16-bit linear PCM samples.
func DecodeAudioPayload(pt byte, payload []byte) ([]int16, bool) {
	switch pt {
	case 0:
		out := make([]int16, len(payload))
		for i, b := range payload {
			out[i] = ULawToLinear16(b)
		}
		return out, true
	case 8:
		out := make([]int16, len(payload))
		for i, b := range payload {
			out[i] = ALawToLinear16(b)
		}
		return out, true
	case 9:
		return DecodeG722To8kHz(payload), true
	default:
		return nil, false
	}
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

// RTPPayload validates an RFC 3550 RTPv2 header (version, CSRC list, header extension,
// and padding) and returns the 7-bit payload type and unpadded payload slice.
func RTPPayload(pkt []byte) (pt byte, payload []byte, ok bool) {
	if len(pkt) < 12 {
		return 0, nil, false
	}
	if (pkt[0] >> 6) != 2 {
		return 0, nil, false
	}
	cc := int(pkt[0] & 0x0F)
	hdrLen := 12 + cc*4
	if len(pkt) < hdrLen {
		return 0, nil, false
	}
	if (pkt[0] & 0x10) != 0 { // X (extension) bit
		if len(pkt) < hdrLen+4 {
			return 0, nil, false
		}
		extWords := int(binary.BigEndian.Uint16(pkt[hdrLen+2 : hdrLen+4]))
		hdrLen += 4 + extWords*4
		if len(pkt) < hdrLen {
			return 0, nil, false
		}
	}
	end := len(pkt)
	if (pkt[0] & 0x20) != 0 { // P (padding) bit
		padLen := int(pkt[end-1])
		if padLen == 0 || padLen > end-hdrLen {
			return 0, nil, false
		}
		end -= padLen
	}
	return pkt[1] & 0x7F, pkt[hdrLen:end], true
}

// ParseRFC2833DTMF extracts a DTMF digit from an RTP telephone-event packet (PT=101).
func ParseRFC2833DTMF(pkt []byte) (digit string, endOfEvent bool, ok bool) {
	return ParseRFC4733DTMF(pkt, 101)
}

// ParseRFC4733DTMF extracts a DTMF digit from an RTP telephone-event packet for expectedPT.
func ParseRFC4733DTMF(pkt []byte, expectedPT byte) (digit string, endOfEvent bool, ok bool) {
	if expectedPT == 0 {
		expectedPT = 101
	}
	pt, payload, valid := RTPPayload(pkt)
	if !valid || pt != expectedPT || len(payload) < 4 {
		return "", false, false
	}
	event := payload[0]
	end := (payload[1] & 0x80) != 0
	const digits = "0123456789*#ABCD!"
	if int(event) >= len(digits) {
		return "", false, false
	}
	return string(digits[event]), end, true
}

// DTMFDeduplicator suppresses redundant RFC 4733 §2.5.1.4 end-of-event retransmissions
// that share the same RTP timestamp.
type DTMFDeduplicator struct {
	mu      sync.Mutex
	hasLast bool
	lastTS  uint32
	lastDig string
}

// Accept returns (digit, true) only once per distinct DTMF end-of-event.
func (d *DTMFDeduplicator) Accept(pkt []byte, expectedPT byte) (string, bool) {
	digit, end, ok := ParseRFC4733DTMF(pkt, expectedPT)
	if !ok || !end || len(pkt) < 8 {
		return "", false
	}
	ts := binary.BigEndian.Uint32(pkt[4:8])
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.hasLast && d.lastTS == ts && d.lastDig == digit {
		return "", false
	}
	d.hasLast = true
	d.lastTS = ts
	d.lastDig = digit
	return digit, true
}

func cryptoRandUint32() uint32 {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return binary.BigEndian.Uint32(b[:])
}

// RandomRTPSSRC returns a non-zero random 32-bit RTP SSRC.
func RandomRTPSSRC() uint32 {
	ssrc := cryptoRandUint32()
	if ssrc == 0 {
		return 1
	}
	return ssrc
}

// BuildRFC4733DTMFPackets synthesizes RFC 4733 §2.5.1.4 telephone-event RTP packets
// (1 start packet + 3 redundant end-of-event packets) for a single DTMF digit.
func BuildRFC4733DTMFPackets(digit string, pt byte, ssrc uint32, seq uint16, ts uint32) ([][]byte, uint16, bool) {
	if len(digit) != 1 {
		return nil, seq, false
	}
	var event byte
	switch digit[0] {
	case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		event = digit[0] - '0'
	case '*':
		event = 10
	case '#':
		event = 11
	case 'A', 'a':
		event = 12
	case 'B', 'b':
		event = 13
	case 'C', 'c':
		event = 14
	case 'D', 'd':
		event = 15
	default:
		return nil, seq, false
	}
	if pt == 0 {
		pt = 101
	}
	const volume = byte(10)
	makePkt := func(marker, end bool, duration uint16) []byte {
		pkt := make([]byte, 16)
		pkt[0] = 0x80 // RTP v2
		pkt[1] = pt & 0x7F
		if marker {
			pkt[1] |= 0x80
		}
		binary.BigEndian.PutUint16(pkt[2:4], seq)
		seq++
		binary.BigEndian.PutUint32(pkt[4:8], ts)
		binary.BigEndian.PutUint32(pkt[8:12], ssrc)
		pkt[12] = event
		pkt[13] = volume & 0x3F
		if end {
			pkt[13] |= 0x80
		}
		binary.BigEndian.PutUint16(pkt[14:16], duration)
		return pkt
	}
	pkts := [][]byte{
		makePkt(true, false, 160),
		makePkt(false, true, 960),
		makePkt(false, true, 960),
		makePkt(false, true, 960),
	}
	return pkts, seq, true
}

// PlayPCMU streams 8kHz PCMU audio frames in 20ms (160-byte) RTP packets into Leg A.
func (s *RelaySession) PlayPCMU(ctx context.Context, pcmu []byte, loop bool) {
	s.PlayPCMUOnLeg(ctx, pcmu, loop, true)
}

// PlayPCMUOnLeg streams 8kHz PCMU audio frames in 20ms (160-byte) RTP packets into Leg A (toLegA=true) or Leg B (toLegA=false).
func (s *RelaySession) PlayPCMUOnLeg(ctx context.Context, pcmu []byte, loop, toLegA bool) {
	if len(pcmu) == 0 || s.closed.Load() {
		return
	}
	ssrc := cryptoRandUint32()
	seq := uint16(cryptoRandUint32())
	ts := cryptoRandUint32()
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
			s.forward(toLegA, pkt)
			seq++
			ts += 160
			offset += 160
		}
	}
}
