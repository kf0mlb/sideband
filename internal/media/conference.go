package media

import (
	"context"
	"encoding/binary"
	"math/rand"
	"sync"
	"time"
)

const frameSamples = 160 // 20ms at 8kHz

// ConferenceParticipant represents one caller in a PCMU conference bridge.
type ConferenceParticipant struct {
	ID     string
	SendFn func(rtpPkt []byte)
	mu     sync.Mutex
	buf    [frameSamples]int16
	hasNew bool
	seq    uint16
	ts     uint32
	ssrc   uint32
}

// PushRTP decodes an incoming 20ms PCMU/PCMA RTP packet into the participant's mixing buffer.
func (p *ConferenceParticipant) PushRTP(pkt []byte) {
	pt, payload, ok := RTPPayload(pkt)
	if !ok {
		return
	}
	samples, decOK := DecodeAudioPayload(pt, payload)
	if !decOK {
		return
	}
	n := len(samples)
	if n > frameSamples {
		n = frameSamples
	}
	p.mu.Lock()
	copy(p.buf[:n], samples[:n])
	for i := n; i < frameSamples; i++ {
		p.buf[i] = 0
	}
	p.hasNew = true
	p.mu.Unlock()
}

// ConferenceRoom mixes 8kHz PCMU audio across N participants every 20ms (excluding self-echo).
type ConferenceRoom struct {
	ID           string
	mu           sync.RWMutex
	participants map[string]*ConferenceParticipant
	cancel       context.CancelFunc
}

// NewConferenceRoom starts a 20ms mixing loop for a conference room.
func NewConferenceRoom(id string) *ConferenceRoom {
	ctx, cancel := context.WithCancel(context.Background())
	r := &ConferenceRoom{
		ID:           id,
		participants: make(map[string]*ConferenceParticipant),
		cancel:       cancel,
	}
	go r.mixLoop(ctx)
	return r
}

// Join adds a participant to the conference room.
func (r *ConferenceRoom) Join(id string, sendFn func([]byte)) *ConferenceParticipant {
	p := &ConferenceParticipant{
		ID:     id,
		SendFn: sendFn,
		seq:    uint16(rand.Intn(65535)),
		ts:     rand.Uint32(),
		ssrc:   rand.Uint32(),
	}
	r.mu.Lock()
	r.participants[id] = p
	r.mu.Unlock()
	return p
}

// Leave removes a participant and returns the remaining participant count.
func (r *ConferenceRoom) Leave(id string) int {
	r.mu.Lock()
	delete(r.participants, id)
	rem := len(r.participants)
	r.mu.Unlock()
	if rem == 0 {
		r.cancel()
	}
	return rem
}

func (r *ConferenceRoom) mixLoop(ctx context.Context) {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.mixOnce()
		}
	}
}

func (r *ConferenceRoom) mixOnce() {
	r.mu.RLock()
	list := make([]*ConferenceParticipant, 0, len(r.participants))
	for _, p := range r.participants {
		list = append(list, p)
	}
	r.mu.RUnlock()

	if len(list) == 0 {
		return
	}

	var total [frameSamples]int32
	localBufs := make([][frameSamples]int16, len(list))

	for idx, p := range list {
		p.mu.Lock()
		if p.hasNew {
			localBufs[idx] = p.buf
			p.hasNew = false
		}
		p.mu.Unlock()
		for i := 0; i < frameSamples; i++ {
			total[i] += int32(localBufs[idx][i])
		}
	}

	for idx, p := range list {
		if p.SendFn == nil {
			continue
		}
		pkt := make([]byte, 12+frameSamples)
		pkt[0] = 0x80
		pkt[1] = 0x00 // PCMU
		binary.BigEndian.PutUint16(pkt[2:4], p.seq)
		binary.BigEndian.PutUint32(pkt[4:8], p.ts)
		binary.BigEndian.PutUint32(pkt[8:12], p.ssrc)
		p.seq++
		p.ts += frameSamples

		for i := 0; i < frameSamples; i++ {
			sample := total[i] - int32(localBufs[idx][i])
			if sample > 32767 {
				sample = 32767
			} else if sample < -32768 {
				sample = -32768
			}
			pkt[12+i] = Linear16ToULaw(int16(sample))
		}
		p.SendFn(pkt)
	}
}
