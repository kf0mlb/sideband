package media

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"sync"
)

// CallRecorder captures Leg A and Leg B PCMU RTP audio and mixes them into a 16-bit 8kHz WAV file.
type CallRecorder struct {
	mu      sync.Mutex
	samplesA []int16
	samplesB []int16
	stopped  bool
}

// NewCallRecorder creates a new CallRecorder.
func NewCallRecorder() *CallRecorder {
	return &CallRecorder{}
}

// PushLegA appends PCMU/PCMA RTP payload from Leg A.
func (r *CallRecorder) PushLegA(pkt []byte) {
	pt, payload, ok := RTPPayload(pkt)
	if !ok {
		return
	}
	samples, decOK := DecodeAudioPayload(pt, payload)
	if !decOK {
		return
	}
	r.mu.Lock()
	if !r.stopped {
		r.samplesA = append(r.samplesA, samples...)
	}
	r.mu.Unlock()
}

// PushLegB appends PCMU/PCMA RTP payload from Leg B.
func (r *CallRecorder) PushLegB(pkt []byte) {
	pt, payload, ok := RTPPayload(pkt)
	if !ok {
		return
	}
	samples, decOK := DecodeAudioPayload(pt, payload)
	if !decOK {
		return
	}
	r.mu.Lock()
	if !r.stopped {
		r.samplesB = append(r.samplesB, samples...)
	}
	r.mu.Unlock()
}

// SaveWAV mixes Leg A and Leg B and writes a standard 8kHz 16-bit mono WAV file.
func (r *CallRecorder) SaveWAV(outPath string) (int, error) {
	r.mu.Lock()
	r.stopped = true
	a := r.samplesA
	b := r.samplesB
	r.mu.Unlock()

	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	if n == 0 {
		return 0, nil
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return 0, err
	}
	f, err := os.Create(outPath)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	dataSize := uint32(n * 2)
	var hdr [44]byte
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], 36+dataSize)
	copy(hdr[8:12], "WAVEfmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1)
	binary.LittleEndian.PutUint16(hdr[22:24], 1)
	binary.LittleEndian.PutUint32(hdr[24:28], 8000)
	binary.LittleEndian.PutUint32(hdr[28:32], 16000)
	binary.LittleEndian.PutUint16(hdr[32:34], 2)
	binary.LittleEndian.PutUint16(hdr[34:36], 16)
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], dataSize)

	if _, err := f.Write(hdr[:]); err != nil {
		return 0, err
	}

	buf := make([]byte, n*2)
	for i := 0; i < n; i++ {
		var mix int32
		if i < len(a) {
			mix += int32(a[i])
		}
		if i < len(b) {
			mix += int32(b[i])
		}
		if mix > 32767 {
			mix = 32767
		} else if mix < -32768 {
			mix = -32768
		}
		binary.LittleEndian.PutUint16(buf[i*2:i*2+2], uint16(int16(mix)))
	}
	if _, err := f.Write(buf); err != nil {
		return 0, err
	}
	return n / 8000, nil
}

// SaveStereoWAV writes a 2-channel (Left=Leg A, Right=Leg B) 8kHz 16-bit PCM WAV file.
func (r *CallRecorder) SaveStereoWAV(outPath string) (int, error) {
	r.mu.Lock()
	r.stopped = true
	a := r.samplesA
	b := r.samplesB
	r.mu.Unlock()

	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	if n == 0 {
		return 0, nil
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return 0, err
	}
	f, err := os.Create(outPath)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	dataSize := uint32(n * 4) // 2 channels * 2 bytes/sample
	var hdr [44]byte
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], 36+dataSize)
	copy(hdr[8:12], "WAVEfmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1)     // PCM
	binary.LittleEndian.PutUint16(hdr[22:24], 2)     // stereo
	binary.LittleEndian.PutUint32(hdr[24:28], 8000)  // sample rate
	binary.LittleEndian.PutUint32(hdr[28:32], 32000) // byte rate
	binary.LittleEndian.PutUint16(hdr[32:34], 4)     // block align
	binary.LittleEndian.PutUint16(hdr[34:36], 16)    // bits per sample
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], dataSize)

	if _, err := f.Write(hdr[:]); err != nil {
		return 0, err
	}

	buf := make([]byte, n*4)
	for i := 0; i < n; i++ {
		var left, right int16
		if i < len(a) {
			left = a[i]
		}
		if i < len(b) {
			right = b[i]
		}
		binary.LittleEndian.PutUint16(buf[i*4:i*4+2], uint16(left))
		binary.LittleEndian.PutUint16(buf[i*4+2:i*4+4], uint16(right))
	}
	if _, err := f.Write(buf); err != nil {
		return 0, err
	}
	return n / 8000, nil
}

// SaveCompressedG711WAV mixes Leg A and Leg B and writes an 8kHz G.711 u-law WAV (AudioFormat=7, 50% smaller).
func (r *CallRecorder) SaveCompressedG711WAV(outPath string) (int, error) {
	r.mu.Lock()
	r.stopped = true
	a := r.samplesA
	b := r.samplesB
	r.mu.Unlock()

	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	if n == 0 {
		return 0, nil
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return 0, err
	}
	f, err := os.Create(outPath)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	dataSize := uint32(n)
	var hdr [44]byte
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], 36+dataSize)
	copy(hdr[8:12], "WAVEfmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 7)    // WAVE_FORMAT_MULAW
	binary.LittleEndian.PutUint16(hdr[22:24], 1)    // mono
	binary.LittleEndian.PutUint32(hdr[24:28], 8000) // sample rate
	binary.LittleEndian.PutUint32(hdr[28:32], 8000) // byte rate
	binary.LittleEndian.PutUint16(hdr[32:34], 1)    // block align
	binary.LittleEndian.PutUint16(hdr[34:36], 8)    // bits per sample
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], dataSize)

	if _, err := f.Write(hdr[:]); err != nil {
		return 0, err
	}

	buf := make([]byte, n)
	for i := 0; i < n; i++ {
		var mix int32
		if i < len(a) {
			mix += int32(a[i])
		}
		if i < len(b) {
			mix += int32(b[i])
		}
		if mix > 32767 {
			mix = 32767
		} else if mix < -32768 {
			mix = -32768
		}
		buf[i] = Linear16ToULaw(int16(mix))
	}
	if _, err := f.Write(buf); err != nil {
		return 0, err
	}
	return n / 8000, nil
}
