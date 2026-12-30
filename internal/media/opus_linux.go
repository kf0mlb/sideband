//go:build linux && cgo

package media

/*
#cgo pkg-config: opus
#include <opus/opus.h>
*/
import "C"
import (
	"fmt"
	"unsafe"
)

// OpusAvailable returns true when built with libopus cgo support on Linux.
func OpusAvailable() bool {
	return true
}

// OpusTranscoder wraps libopus encoder/decoder state for 48 kHz Opus <-> 8 kHz PCMU transcoding.
type OpusTranscoder struct {
	enc *C.OpusEncoder
	dec *C.OpusDecoder
}

// NewOpusTranscoder initializes a libopus 48 kHz mono encoder and decoder.
func NewOpusTranscoder() (*OpusTranscoder, error) {
	var errCode C.int
	enc := C.opus_encoder_create(48000, 1, C.OPUS_APPLICATION_VOIP, &errCode)
	if errCode != C.OPUS_OK || enc == nil {
		return nil, fmt.Errorf("opus_encoder_create failed: %d", int(errCode))
	}
	dec := C.opus_decoder_create(48000, 1, &errCode)
	if errCode != C.OPUS_OK || dec == nil {
		C.opus_encoder_destroy(enc)
		return nil, fmt.Errorf("opus_decoder_create failed: %d", int(errCode))
	}
	return &OpusTranscoder{enc: enc, dec: dec}, nil
}

// Close frees the underlying libopus C resources.
func (o *OpusTranscoder) Close() {
	if o == nil {
		return
	}
	if o.enc != nil {
		C.opus_encoder_destroy(o.enc)
		o.enc = nil
	}
	if o.dec != nil {
		C.opus_decoder_destroy(o.dec)
		o.dec = nil
	}
}

// Encode8kHzToOpus upsamples 8 kHz linear PCM (160 samples = 20ms) to 48 kHz and encodes to Opus.
func (o *OpusTranscoder) Encode8kHzToOpus(pcm8k []int16) ([]byte, error) {
	if o == nil || o.enc == nil {
		return nil, fmt.Errorf("opus encoder not initialized")
	}
	pcm48k := make([]int16, len(pcm8k)*6)
	for i, s := range pcm8k {
		for k := 0; k < 6; k++ {
			pcm48k[i*6+k] = s
		}
	}
	out := make([]byte, 1275)
	n := C.opus_encode(o.enc, (*C.opus_int16)(unsafe.Pointer(&pcm48k[0])), C.int(len(pcm48k)),
		(*C.uchar)(unsafe.Pointer(&out[0])), C.opus_int32(len(out)))
	if n < 0 {
		return nil, fmt.Errorf("opus_encode failed: %d", int(n))
	}
	return out[:int(n)], nil
}

// DecodeOpusTo8kHz decodes an Opus frame at 48 kHz and decimates 6:1 to 8 kHz linear PCM.
func (o *OpusTranscoder) DecodeOpusTo8kHz(opusPkt []byte) ([]int16, error) {
	if o == nil || o.dec == nil || len(opusPkt) == 0 {
		return nil, fmt.Errorf("opus decoder not initialized")
	}
	pcm48k := make([]int16, 960*6)
	n := C.opus_decode(o.dec, (*C.uchar)(unsafe.Pointer(&opusPkt[0])), C.opus_int32(len(opusPkt)),
		(*C.opus_int16)(unsafe.Pointer(&pcm48k[0])), C.int(len(pcm48k)), 0)
	if n < 0 {
		return nil, fmt.Errorf("opus_decode failed: %d", int(n))
	}
	samples48k := int(n)
	out := make([]int16, 0, samples48k/6)
	for i := 0; i+5 < samples48k; i += 6 {
		var sum int32
		for k := 0; k < 6; k++ {
			sum += int32(pcm48k[i+k])
		}
		out = append(out, int16(sum/6))
	}
	return out, nil
}
