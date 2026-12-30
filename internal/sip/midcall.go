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

// ParkedCall holds a call parked in a location-scoped orbit (e.g. loc 1 + orbit 701) on MOH.
type ParkedCall struct {
	Key          string
	Orbit        string
	LocationID   int64
	LocationName string
	FromNumber   string
	Call         *ActiveCall
	CancelMOH    context.CancelFunc
	ParkedAt     time.Time
}

// ParkedCallSummary is a JSON-friendly view for centralized receptionists.
type ParkedCallSummary struct {
	Key          string `json:"key"`
	Orbit        string `json:"orbit"`
	LocationID   int64  `json:"location_id"`
	LocationName string `json:"location_name"`
	FromNumber   string `json:"from_number"`
	Seconds      int    `json:"seconds"`
}

func parkKey(locID int64, orbit string) string {
	return fmt.Sprintf("%d:%s", locID, orbit)
}

func (s *Server) parkCall(call *ActiveCall) string {
	locID := call.LocationID
	locName := call.LocationName
	if locID == 0 {
		if ext, err := s.store.GetExtensionByNumber(call.FromNumber); err == nil && ext.LocationID != nil {
			locID = *ext.LocationID
			locName = ext.LocationName
		}
	}
	if locName == "" {
		locName = "Default"
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	orbit := ""
	for i := 701; i <= 709; i++ {
		candidate := fmt.Sprintf("%d", i)
		if _, used := s.parkedCalls[parkKey(locID, candidate)]; !used {
			orbit = candidate
			break
		}
	}
	if orbit == "" {
		orbit = "701"
	}
	key := parkKey(locID, orbit)

	mohCtx, cancelMOH := context.WithCancel(context.Background())
	moh := media.GenerateBeepPCMU(392.0, 800)
	go call.Relay.PlayPCMU(mohCtx, moh, true)

	s.parkedCalls[key] = &ParkedCall{
		Key:          key,
		Orbit:        orbit,
		LocationID:   locID,
		LocationName: locName,
		FromNumber:   call.FromNumber,
		Call:         call,
		CancelMOH:    cancelMOH,
		ParkedAt:     time.Now(),
	}
	if s.blf != nil {
		s.blf.PublishState(key, BLFBusy)
	}
	return orbit
}

func (s *Server) retrieveParkedCallLocal(ctx context.Context, retriever *ActiveCall, callerExt, orbit string, legALocalPort int) error {
	var locID int64
	if ext, err := s.store.GetExtensionByNumber(callerExt); err == nil && ext.LocationID != nil {
		locID = *ext.LocationID
	}
	return s.retrieveParkedByKey(ctx, retriever, parkKey(locID, orbit), legALocalPort)
}

func (s *Server) retrieveParkedCallCrossSite(ctx context.Context, retriever *ActiveCall, callerExt, siteCode, orbit string, legALocalPort int) error {
	loc, err := s.store.GetLocationBySiteCode(siteCode)
	if err != nil {
		return fmt.Errorf("unknown site code %s", siteCode)
	}
	allowed, err := s.store.ListAccessibleLocationIDs(callerExt)
	if err != nil {
		return err
	}
	hasAccess := false
	for _, id := range allowed {
		if id == loc.ID {
			hasAccess = true
			break
		}
	}
	if !hasAccess {
		return fmt.Errorf("extension %s does not have access to location %s", callerExt, loc.Name)
	}
	return s.retrieveParkedByKey(ctx, retriever, parkKey(loc.ID, orbit), legALocalPort)
}

func (s *Server) retrieveParkedByKey(ctx context.Context, retriever *ActiveCall, key string, legALocalPort int) error {
	s.mu.Lock()
	parked, ok := s.parkedCalls[key]
	if ok {
		delete(s.parkedCalls, key)
	}
	s.mu.Unlock()

	if !ok {
		return fmt.Errorf("no parked call at %s", key)
	}
	if s.blf != nil {
		s.blf.PublishState(key, BLFIdle)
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

// ListParkedCallsForExtension returns active parked calls across all locations the extension can access.
func (s *Server) ListParkedCallsForExtension(ext string) []ParkedCallSummary {
	allowed, err := s.store.ListAccessibleLocationIDs(ext)
	if err != nil {
		return nil
	}
	allowedSet := make(map[int64]bool, len(allowed))
	for _, id := range allowed {
		allowedSet[id] = true
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []ParkedCallSummary
	for _, p := range s.parkedCalls {
		if p.LocationID == 0 || allowedSet[p.LocationID] {
			out = append(out, ParkedCallSummary{
				Key:          p.Key,
				Orbit:        p.Orbit,
				LocationID:   p.LocationID,
				LocationName: p.LocationName,
				FromNumber:   p.FromNumber,
				Seconds:      int(time.Since(p.ParkedAt).Seconds()),
			})
		}
	}
	return out
}

// PickupParkedToExtension rings a receptionist's registered endpoint (Yealink or WebRTC) and bridges it to a parked call.
func (s *Server) PickupParkedToExtension(ext, key string) error {
	s.mu.Lock()
	parked, ok := s.parkedCalls[key]
	if ok {
		delete(s.parkedCalls, key)
	}
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("parked call %s no longer available", key)
	}
	if s.blf != nil {
		s.blf.PublishState(key, BLFIdle)
	}
	parked.CancelMOH()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		call := &ActiveCall{
			ID:         fmt.Sprintf("pickup-%d", time.Now().UnixNano()),
			Direction:  "internal",
			FromNumber: parked.FromNumber,
			ToNumber:   ext,
			Relay:      media.NewRelaySession(s.pool),
		}
		if err := s.ringExtension(ctx, call, parked.FromNumber, ext, 0); err != nil {
			log.Printf("pickup %s -> %s failed: %v", key, ext, err)
			return
		}
		// Bridge call's Leg B (receptionist) with parked.Call's Leg A (caller).
		call.Relay.SetLegBPacketHook(func(pkt []byte) {
			parked.Call.Relay.SendToLegA(pkt)
		})
		parked.Call.Relay.SetLegAPacketHook(func(pkt []byte) {
			call.Relay.SendToLegB(pkt)
		})
	}()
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
	var dtmfDedup media.DTMFDeduplicator
	dtmfPT := byte(101)
	if call.LegAOffer != nil && call.LegAOffer.DTMFPT > 0 {
		dtmfPT = byte(call.LegAOffer.DTMFPT)
	}
	call.Relay.SetLegAPacketHook(func(pkt []byte) {
		if d, ok := dtmfDedup.Accept(pkt, dtmfPT); ok {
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

func parseReplacesValue(raw string) (callID, toTag, fromTag string) {
	decoded, _ := url.QueryUnescape(raw)
	parts := strings.Split(decoded, ";")
	callID = strings.TrimSpace(parts[0])
	for _, p := range parts[1:] {
		kv := strings.SplitN(strings.TrimSpace(p), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch strings.ToLower(kv[0]) {
		case "to-tag":
			toTag = kv[1]
		case "from-tag":
			fromTag = kv[1]
		}
	}
	return callID, toTag, fromTag
}

func (s *Server) findReplacedCall(excludeCallID, replacesCallID, toTag, fromTag string) *ActiveCall {
	if replacesCallID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	matchDialog := func(dlgID string) bool {
		if dlgID == "" || !strings.Contains(dlgID, replacesCallID) {
			return false
		}
		if toTag != "" && !strings.Contains(dlgID, toTag) {
			return false
		}
		if fromTag != "" && !strings.Contains(dlgID, fromTag) {
			return false
		}
		return true
	}
	for _, c := range s.activeCalls {
		if excludeCallID != "" && c.ID == excludeCallID {
			continue
		}
		if c.ID == replacesCallID {
			return c
		}
		if (c.LegAServer != nil && matchDialog(c.LegAServer.ID)) || (c.LegBClient != nil && matchDialog(c.LegBClient.ID)) {
			return c
		}
	}
	return nil
}

func (s *Server) handleAttendedTransfer(callA *ActiveCall, referTo string) {
	// Extract Replaces=<call-id>;to-tag=...;from-tag=... from Refer-To URI query (RFC 3891 §3).
	idx := strings.Index(referTo, "Replaces=")
	if idx < 0 {
		return
	}
	raw := referTo[idx+len("Replaces="):]
	if end := strings.IndexAny(raw, "&>"); end >= 0 {
		raw = raw[:end]
	}
	replacesCallID, toTag, fromTag := parseReplacesValue(raw)
	callB := s.findReplacedCall(callA.ID, replacesCallID, toTag, fromTag)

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
	// RFC 3515 / 3891: Tear down transferor's Leg A dialogs so the transferring phone clears.
	go func() {
		if callA.LegAServer != nil {
			_ = callA.LegAServer.Bye(context.Background())
		}
		if callB.LegAServer != nil {
			_ = callB.LegAServer.Bye(context.Background())
		}
	}()
}
