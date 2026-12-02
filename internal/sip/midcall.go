package sip

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"

	"sideband/internal/media"
	"sideband/internal/store"
)

// ParkedCall holds a call parked in a numbered orbit (701..709) on MOH.
type ParkedCall struct {
	Orbit      string
	Call       *ActiveCall
	CancelMOH  context.CancelFunc
	ParkedAt   time.Time
}

func (s *Server) parkCall(call *ActiveCall) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	orbit := ""
	for i := 701; i <= 709; i++ {
		candidate := fmt.Sprintf("%d", i)
		if _, used := s.parkedCalls[candidate]; !used {
			orbit = candidate
			break
		}
	}
	if orbit == "" {
		orbit = "701"
	}

	mohCtx, cancelMOH := context.WithCancel(context.Background())
	moh := media.GenerateBeepPCMU(392.0, 800)
	go call.Relay.PlayPCMU(mohCtx, moh, true)

	s.parkedCalls[orbit] = &ParkedCall{
		Orbit:     orbit,
		Call:      call,
		CancelMOH: cancelMOH,
		ParkedAt:  time.Now(),
	}
	if s.blf != nil {
		s.blf.PublishState(orbit, BLFBusy)
	}
	return orbit
}

func (s *Server) retrieveParkedCall(ctx context.Context, retriever *ActiveCall, orbit string, legALocalPort int) error {
	s.mu.Lock()
	parked, ok := s.parkedCalls[orbit]
	if ok {
		delete(s.parkedCalls, orbit)
	}
	s.mu.Unlock()

	if !ok {
		return fmt.Errorf("no parked call at orbit %s", orbit)
	}
	if s.blf != nil {
		s.blf.PublishState(orbit, BLFIdle)
	}
	parked.CancelMOH()

	if err := s.answerLegAForPBXMedia(retriever, legALocalPort); err != nil {
		return err
	}

	// Cross-wire RTP between the retriever's Leg A and the parked call's Leg A.
	retriever.Relay.SetLegAPacketHook(func(pkt []byte) {
		parked.Call.Relay.SendToLegA(pkt)
	})
	parked.Call.Relay.SetLegAPacketHook(func(pkt []byte) {
		retriever.Relay.SendToLegA(pkt)
	})

	<-ctx.Done()
	retriever.Relay.SetLegAPacketHook(nil)
	parked.Call.Relay.SetLegAPacketHook(nil)
	return nil
}

func (s *Server) joinConference(ctx context.Context, call *ActiveCall, roomID string, legALocalPort int) error {
	if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
		return err
	}

	s.mu.Lock()
	room, ok := s.conferences[roomID]
	if !ok {
		room = media.NewConferenceRoom(roomID)
		s.conferences[roomID] = room
	}
	s.mu.Unlock()

	part := room.Join(call.ID, func(pkt []byte) {
		call.Relay.SendToLegA(pkt)
	})
	call.Relay.SetLegAPacketHook(func(pkt []byte) {
		part.PushRTP(pkt)
	})

	<-ctx.Done()
	call.Relay.SetLegAPacketHook(nil)
	if rem := room.Leave(call.ID); rem == 0 {
		s.mu.Lock()
		delete(s.conferences, roomID)
		s.mu.Unlock()
	}
	return nil
}

func (s *Server) joinPINProtectedConference(ctx context.Context, call *ActiveCall, room *store.ConferenceRoom, legALocalPort int) error {
	if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
		return err
	}

	// Play prompt beep and collect 6-digit weekly PIN via RFC 2833 DTMF.
	beep := media.GenerateBeepPCMU(660, 350)
	beepCtx, beepCancel := context.WithTimeout(ctx, 400*time.Millisecond)
	call.Relay.PlayPCMU(beepCtx, beep, false)
	beepCancel()

	digitCh := make(chan string, 16)
	call.Relay.SetLegAPacketHook(func(pkt []byte) {
		if d, end, ok := media.ParseRFC2833DTMF(pkt); ok && end {
			select {
			case digitCh <- d:
			default:
			}
		}
	})

	var entered strings.Builder
	deadline := time.After(20 * time.Second)
	for entered.Len() < len(room.CurrentPIN) {
		select {
		case d := <-digitCh:
			if d == "#" {
				break
			}
			entered.WriteString(d)
		case <-deadline:
			call.Relay.SetLegAPacketHook(nil)
			return fmt.Errorf("conference %s PIN entry timed out", room.Number)
		case <-ctx.Done():
			call.Relay.SetLegAPacketHook(nil)
			return ctx.Err()
		}
	}
	call.Relay.SetLegAPacketHook(nil)

	if entered.String() != room.CurrentPIN {
		errBeep := media.GenerateBeepPCMU(220, 600)
		errCtx, errCancel := context.WithTimeout(ctx, 700*time.Millisecond)
		call.Relay.PlayPCMU(errCtx, errBeep, false)
		errCancel()
		return fmt.Errorf("invalid PIN for conference room %s", room.Number)
	}

	return s.joinConference(ctx, call, room.Number, legALocalPort)
}

func (s *Server) whisperOrBarge(ctx context.Context, supervisor *ActiveCall, targetExt string, barge bool, legALocalPort int) error {
	s.mu.RLock()
	var targetCall *ActiveCall
	for _, c := range s.activeCalls {
		if c.ID != supervisor.ID && (c.FromNumber == targetExt || c.ToNumber == targetExt) {
			targetCall = c
			break
		}
	}
	s.mu.RUnlock()

	if targetCall == nil {
		return fmt.Errorf("no active call found for extension %s", targetExt)
	}
	if err := s.answerLegAForPBXMedia(supervisor, legALocalPort); err != nil {
		return err
	}

	targetIsLegA := targetCall.FromNumber == targetExt

	// Supervisor hears target's call audio.
	targetCall.Relay.SetLegAPacketHook(func(pkt []byte) {
		supervisor.Relay.SendToLegA(pkt)
	})
	targetCall.Relay.SetLegBPacketHook(func(pkt []byte) {
		supervisor.Relay.SendToLegA(pkt)
	})

	// Supervisor's speech goes only to target (Whisper) or to both legs (Barge).
	supervisor.Relay.SetLegAPacketHook(func(pkt []byte) {
		if targetIsLegA {
			targetCall.Relay.SendToLegA(pkt)
			if barge {
				targetCall.Relay.SendToLegB(pkt)
			}
		} else {
			targetCall.Relay.SendToLegB(pkt)
			if barge {
				targetCall.Relay.SendToLegA(pkt)
			}
		}
	})

	<-ctx.Done()
	supervisor.Relay.SetLegAPacketHook(nil)
	targetCall.Relay.SetLegAPacketHook(nil)
	targetCall.Relay.SetLegBPacketHook(nil)
	return nil
}

func (s *Server) handleAttendedTransfer(callA *ActiveCall, referTo string) {
	// Extract Replaces=<call-id>;... from Refer-To URI query.
	idx := strings.Index(referTo, "Replaces=")
	if idx < 0 {
		return
	}
	raw := referTo[idx+len("Replaces="):]
	if semi := strings.IndexAny(raw, ";&>"); semi >= 0 {
		raw = raw[:semi]
	}
	replacesCallID, _ := url.QueryUnescape(raw)

	s.mu.RLock()
	var callB *ActiveCall
	for _, c := range s.activeCalls {
		if c.ID != callA.ID && (c.ID == replacesCallID || (c.LegAServer != nil && strings.Contains(c.LegAServer.ID, replacesCallID))) {
			callB = c
			break
		}
	}
	s.mu.RUnlock()

	if callB == nil {
		log.Printf("sip: attended transfer could not find replaced call %q", replacesCallID)
		return
	}

	log.Printf("sip: attended transfer bridging %s <-> %s", callA.ID, callB.ID)
	callA.Relay.SetLegBPacketHook(func(pkt []byte) {
		callB.Relay.SendToLegB(pkt)
	})
	callB.Relay.SetLegBPacketHook(func(pkt []byte) {
		callA.Relay.SendToLegB(pkt)
	})
}
