//go:build !linux || !cgo

package media

import "fmt"

// OpusAvailable returns false when built without Linux cgo libopus.
func OpusAvailable() bool {
	return false
}

// OpusTranscoder is a stub on non-Linux or CGO_ENABLED=0 builds.
type OpusTranscoder struct{}

// NewOpusTranscoder returns an error when libopus cgo support is not compiled in.
func NewOpusTranscoder() (*OpusTranscoder, error) {
	return nil, fmt.Errorf("opus requires a Linux cgo build with libopus-dev")
}

// Close is a no-op on stub builds.
func (o *OpusTranscoder) Close() {}

// Encode8kHzToOpus returns an error on stub builds.
func (o *OpusTranscoder) Encode8kHzToOpus(pcm8k []int16) ([]byte, error) {
	return nil, fmt.Errorf("opus requires a Linux cgo build with libopus-dev")
}

// DecodeOpusTo8kHz returns an error on stub builds.
func (o *OpusTranscoder) DecodeOpusTo8kHz(opusPkt []byte) ([]int16, error) {
	return nil, fmt.Errorf("opus requires a Linux cgo build with libopus-dev")
}
