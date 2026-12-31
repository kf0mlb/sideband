package media

import (
	"bufio"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// CallRecorder captures Leg A and Leg B RTP audio into temporary PCM files on disk
// and streams them into mono, stereo, or G.711 u-law WAV files without unbounded RAM usage.
type CallRecorder struct {
	mu      sync.Mutex
	fileA   *os.File
	bufA    *bufio.Writer
	countA  int
	fileB   *os.File
	bufB    *bufio.Writer
	countB  int
	stopped bool
}

// NewCallRecorder creates a new disk-backed CallRecorder.
func NewCallRecorder() *CallRecorder {
	return &CallRecorder{}
}

func (r *CallRecorder) ensureLegA() error {
	if r.fileA != nil {
		return nil
	}
	f, err := os.CreateTemp("", "sideband-rec-a-*.pcm")
	if err != nil {
		return err
	}
	r.fileA = f
	r.bufA = bufio.NewWriterSize(f, 16*1024)
	return nil
}

func (r *CallRecorder) ensureLegB() error {
	if r.fileB != nil {
		return nil
	}
	f, err := os.CreateTemp("", "sideband-rec-b-*.pcm")
	if err != nil {
		return err
	}
	r.fileB = f
	r.bufB = bufio.NewWriterSize(f, 16*1024)
	return nil
}

func writeSamplesLE(w *bufio.Writer, samples []int16) error {
	var raw [320 * 2]byte
	for len(samples) > 0 {
		chunk := samples
		if len(chunk) > 320 {
			chunk = chunk[:320]
		}
		for i, s := range chunk {
			binary.LittleEndian.PutUint16(raw[i*2:i*2+2], uint16(s))
		}
		if _, err := w.Write(raw[:len(chunk)*2]); err != nil {
			return err
		}
		samples = samples[len(chunk):]
	}
	return nil
}

// PushLegA appends decoded RTP audio from Leg A to its temp PCM stream.
func (r *CallRecorder) PushLegA(pkt []byte) {
	pt, payload, ok := RTPPayload(pkt)
	if !ok {
		return
	}
	samples, decOK := DecodeAudioPayload(pt, payload)
	if !decOK || len(samples) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return
	}
	if err := r.ensureLegA(); err != nil {
		return
	}
	if err := writeSamplesLE(r.bufA, samples); err == nil {
		r.countA += len(samples)
	}
}

// PushLegB appends decoded RTP audio from Leg B to its temp PCM stream.
func (r *CallRecorder) PushLegB(pkt []byte) {
	pt, payload, ok := RTPPayload(pkt)
	if !ok {
		return
	}
	samples, decOK := DecodeAudioPayload(pt, payload)
	if !decOK || len(samples) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return
	}
	if err := r.ensureLegB(); err != nil {
		return
	}
	if err := writeSamplesLE(r.bufB, samples); err == nil {
		r.countB += len(samples)
	}
}

// Close discards any open temporary recording buffers and removes temp files.
func (r *CallRecorder) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = true
	if r.fileA != nil {
		name := r.fileA.Name()
		_ = r.fileA.Close()
		_ = os.Remove(name)
		r.fileA = nil
		r.bufA = nil
	}
	if r.fileB != nil {
		name := r.fileB.Name()
		_ = r.fileB.Close()
		_ = os.Remove(name)
		r.fileB = nil
		r.bufB = nil
	}
}

func (r *CallRecorder) prepareRead() (fA, fB *os.File, total int) {
	r.mu.Lock()
	r.stopped = true
	if r.bufA != nil {
		_ = r.bufA.Flush()
	}
	if r.bufB != nil {
		_ = r.bufB.Flush()
	}
	if r.fileA != nil {
		_, _ = r.fileA.Seek(0, io.SeekStart)
		fA = r.fileA
	}
	if r.fileB != nil {
		_, _ = r.fileB.Seek(0, io.SeekStart)
		fB = r.fileB
	}
	total = r.countA
	if r.countB > total {
		total = r.countB
	}
	r.mu.Unlock()
	return fA, fB, total
}

func readPCMChunk(f *os.File, buf []byte, out []int16) int {
	if f == nil {
		return 0
	}
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return 0
	}
	samples := n / 2
	for i := 0; i < samples; i++ {
		out[i] = int16(binary.LittleEndian.Uint16(buf[i*2 : i*2+2]))
	}
	return samples
}

// SaveWAV mixes Leg A and Leg B and writes a standard 8kHz 16-bit mono WAV file.
func (r *CallRecorder) SaveWAV(outPath string) (int, error) {
	fA, fB, total := r.prepareRead()
	if total == 0 {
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

	dataSize := uint32(total * 2)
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

	bw := bufio.NewWriterSize(f, 32*1024)
	if _, err := bw.Write(hdr[:]); err != nil {
		return 0, err
	}

	const chunkSamples = 4096
	rawA := make([]byte, chunkSamples*2)
	rawB := make([]byte, chunkSamples*2)
	pcmA := make([]int16, chunkSamples)
	pcmB := make([]int16, chunkSamples)
	outBuf := make([]byte, chunkSamples*2)

	remaining := total
	for remaining > 0 {
		step := chunkSamples
		if remaining < step {
			step = remaining
		}
		nA := readPCMChunk(fA, rawA[:step*2], pcmA)
		nB := readPCMChunk(fB, rawB[:step*2], pcmB)
		for i := 0; i < step; i++ {
			var mix int32
			if i < nA {
				mix += int32(pcmA[i])
			}
			if i < nB {
				mix += int32(pcmB[i])
			}
			if mix > 32767 {
				mix = 32767
			} else if mix < -32768 {
				mix = -32768
			}
			binary.LittleEndian.PutUint16(outBuf[i*2:i*2+2], uint16(int16(mix)))
		}
		if _, err := bw.Write(outBuf[:step*2]); err != nil {
			return 0, err
		}
		remaining -= step
	}
	if err := bw.Flush(); err != nil {
		return 0, err
	}
	return total / 8000, nil
}

// SaveStereoWAV writes a 2-channel (Left=Leg A, Right=Leg B) 8kHz 16-bit PCM WAV file.
func (r *CallRecorder) SaveStereoWAV(outPath string) (int, error) {
	fA, fB, total := r.prepareRead()
	if total == 0 {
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

	dataSize := uint32(total * 4)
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

	bw := bufio.NewWriterSize(f, 32*1024)
	if _, err := bw.Write(hdr[:]); err != nil {
		return 0, err
	}

	const chunkSamples = 4096
	rawA := make([]byte, chunkSamples*2)
	rawB := make([]byte, chunkSamples*2)
	pcmA := make([]int16, chunkSamples)
	pcmB := make([]int16, chunkSamples)
	outBuf := make([]byte, chunkSamples*4)

	remaining := total
	for remaining > 0 {
		step := chunkSamples
		if remaining < step {
			step = remaining
		}
		nA := readPCMChunk(fA, rawA[:step*2], pcmA)
		nB := readPCMChunk(fB, rawB[:step*2], pcmB)
		for i := 0; i < step; i++ {
			var left, right int16
			if i < nA {
				left = pcmA[i]
			}
			if i < nB {
				right = pcmB[i]
			}
			binary.LittleEndian.PutUint16(outBuf[i*4:i*4+2], uint16(left))
			binary.LittleEndian.PutUint16(outBuf[i*4+2:i*4+4], uint16(right))
		}
		if _, err := bw.Write(outBuf[:step*4]); err != nil {
			return 0, err
		}
		remaining -= step
	}
	if err := bw.Flush(); err != nil {
		return 0, err
	}
	return total / 8000, nil
}

// SaveCompressedG711WAV mixes Leg A and Leg B and writes an 8kHz G.711 u-law WAV (AudioFormat=7, 50% smaller).
func (r *CallRecorder) SaveCompressedG711WAV(outPath string) (int, error) {
	fA, fB, total := r.prepareRead()
	if total == 0 {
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

	dataSize := uint32(total)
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

	bw := bufio.NewWriterSize(f, 32*1024)
	if _, err := bw.Write(hdr[:]); err != nil {
		return 0, err
	}

	const chunkSamples = 4096
	rawA := make([]byte, chunkSamples*2)
	rawB := make([]byte, chunkSamples*2)
	pcmA := make([]int16, chunkSamples)
	pcmB := make([]int16, chunkSamples)
	outBuf := make([]byte, chunkSamples)

	remaining := total
	for remaining > 0 {
		step := chunkSamples
		if remaining < step {
			step = remaining
		}
		nA := readPCMChunk(fA, rawA[:step*2], pcmA)
		nB := readPCMChunk(fB, rawB[:step*2], pcmB)
		for i := 0; i < step; i++ {
			var mix int32
			if i < nA {
				mix += int32(pcmA[i])
			}
			if i < nB {
				mix += int32(pcmB[i])
			}
			if mix > 32767 {
				mix = 32767
			} else if mix < -32768 {
				mix = -32768
			}
			outBuf[i] = Linear16ToULaw(int16(mix))
		}
		if _, err := bw.Write(outBuf[:step]); err != nil {
			return 0, err
		}
		remaining -= step
	}
	if err := bw.Flush(); err != nil {
		return 0, err
	}
	return total / 8000, nil
}
