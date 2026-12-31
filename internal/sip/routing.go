package sip

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"sideband/internal/media"
	"sideband/internal/notify"
	"sideband/internal/store"
)

func (s *Server) routeDestination(ctx context.Context, call *ActiveCall, fromNum, destType, destID string, legALocalPort int) error {
	switch destType {
	case "extension":
		return s.ringExtension(ctx, call, fromNum, destID, legALocalPort)
	case "ring_group":
		if rg, err := s.store.GetRingGroupByNumber(destID); err == nil {
			return s.executeRingGroup(ctx, call, fromNum, rg, legALocalPort)
		}
	case "ivr":
		if ivr, err := s.store.GetIVRByNumber(destID); err == nil {
			return s.executeIVR(ctx, call, fromNum, ivr, legALocalPort)
		}
	case "queue":
		if q, err := s.store.GetCallQueueByNumber(destID); err == nil {
			return s.executeCallQueue(ctx, call, fromNum, q, legALocalPort)
		}
	case "voicemail":
		boxID, _ := strconv.ParseInt(destID, 10, 64)
		return s.executeVoicemail(ctx, call, fromNum, boxID, legALocalPort)
	case "conference":
		if conf, err := s.store.GetConferenceRoomByNumber(destID); err == nil {
			return s.joinPINProtectedConference(ctx, call, conf, legALocalPort)
		}
	case "hangup":
		return fmt.Errorf("call ended by route")
	}
	return fmt.Errorf("unknown destination %s:%s", destType, destID)
}

func (s *Server) answerLegAForPBXMedia(call *ActiveCall, legALocalPort int) error {
	now := time.Now().UTC()
	if call.AnsweredAt == nil {
		call.AnsweredAt = &now
	}
	if call.LegAServer != nil {
		sdpA := s.buildLegASDP(call, legALocalPort)
		return s.respondLegASDP(call, sdpA)
	}
	if call.LegAWebRTC != "" && s.hub != nil {
		s.hub.NotifyConnected(call.LegAWebRTC, call.ID)
	}
	return nil
}

func (s *Server) loadPromptOrTone(promptID *int64, freqHz float64, ms int) []byte {
	return s.resolveGreetingOrTone(promptID, "", "", "", "", freqHz, ms)
}

func defaultGreeting(kind, name, number string) string {
	label := strings.TrimSpace(name)
	if label == "" {
		label = number
	}
	if label == "" {
		label = "our office"
	}
	switch kind {
	case "voicemail", "extension":
		return fmt.Sprintf("You have reached %s. Please leave a message after the tone.", label)
	case "ring_group":
		return fmt.Sprintf("Thank you for calling %s. Please hold while we connect your call.", label)
	case "ivr":
		return fmt.Sprintf("Welcome to %s. Please listen carefully to the following options.", label)
	case "queue":
		return fmt.Sprintf("Thank you for calling %s. All agents are currently busy. Please stay on the line for the next available representative.", label)
	default:
		return fmt.Sprintf("Thank you for calling %s.", label)
	}
}

func (s *Server) resolveGreetingOrTone(promptID *int64, greetingPath, cacheKey, ttsText, defaultText string, freqHz float64, ms int) []byte {
	if promptID != nil && *promptID > 0 {
		if p, err := s.store.GetAudioPrompt(*promptID); err == nil {
			if pcmu, loadErr := media.LoadWAVAsPCMU(p.FilePath); loadErr == nil {
				return pcmu
			}
		}
	}
	if greetingPath != "" {
		if pcmu, loadErr := media.LoadWAVAsPCMU(greetingPath); loadErr == nil {
			return pcmu
		}
	}
	text := strings.TrimSpace(ttsText)
	if text == "" {
		text = strings.TrimSpace(defaultText)
	}
	if text != "" {
		if pcmu, err := media.SynthesizeGreetingPCMU(cacheKey, text); err == nil && len(pcmu) > 0 {
			return pcmu
		} else if err != nil {
			log.Printf("tts: synthesis failed (%s): %v", cacheKey, err)
		}
	}
	if freqHz > 0 && ms > 0 {
		return media.GenerateBeepPCMU(freqHz, ms)
	}
	return nil
}

func (s *Server) executeRingGroup(ctx context.Context, call *ActiveCall, fromNum string, rg *store.RingGroup, legALocalPort int) error {
	call.appendRoute("Ring Group " + rg.Number)
	if (rg.PromptID != nil && *rg.PromptID > 0) || strings.TrimSpace(rg.TTSText) != "" {
		if err := s.answerLegAForPBXMedia(call, legALocalPort); err == nil {
			if pcmu := s.resolveGreetingOrTone(rg.PromptID, "", "rg_"+rg.Number, rg.TTSText, defaultGreeting("ring_group", rg.Name, rg.Number), 0, 0); len(pcmu) > 0 {
				playCtx, playCancel := context.WithTimeout(ctx, 15*time.Second)
				call.Relay.PlayPCMU(playCtx, pcmu, false)
				playCancel()
			}
		}
	}
	members := splitCSV(rg.Members)
	var activeMembers []string
	for _, m := range members {
		if mExt, err := s.store.GetExtensionByNumber(m); err == nil {
			fwd := parseExtensionForwarding(mExt)
			if !activeStatusRule(mExt, fwd).AcceptRingGroups {
				continue
			}
		}
		activeMembers = append(activeMembers, m)
	}
	members = activeMembers
	if len(members) == 0 {
		return s.routeDestination(ctx, call, fromNum, rg.OverflowType, rg.OverflowID, legALocalPort)
	}
	timeout := time.Duration(rg.RingTimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 25 * time.Second
	}

	if rg.Strategy == "hunt" {
		perMember := timeout / time.Duration(len(members))
		if perMember < 5*time.Second {
			perMember = 5 * time.Second
		}
		for _, m := range members {
			mCtx, cancel := context.WithTimeout(ctx, perMember)
			err := s.ringExtension(mCtx, call, fromNum, m, legALocalPort)
			cancel()
			if err == nil {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
	} else {
		// Simultaneous ring across all member extensions.
		rgCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		resCh := make(chan error, len(members))
		for _, m := range members {
			ext := m
			go func() {
				resCh <- s.ringExtension(rgCtx, call, fromNum, ext, legALocalPort)
			}()
		}
		for range members {
			if err := <-resCh; err == nil {
				return nil
			}
		}
	}

	if rg.OverflowType != "" && rg.OverflowID != "" {
		return s.routeDestination(ctx, call, fromNum, rg.OverflowType, rg.OverflowID, legALocalPort)
	}
	return fmt.Errorf("ring group %s unanswered", rg.Number)
}

func (s *Server) executeIVR(ctx context.Context, call *ActiveCall, fromNum string, ivr *store.IVR, legALocalPort int) error {
	call.appendRoute("IVR " + ivr.Number)
	if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
		return err
	}

	digitCh := make(chan string, 4)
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
	defer func() {
		if call.Recorder != nil && call.RecordingActive {
			call.Relay.SetLegAPacketHook(call.Recorder.PushLegA)
		} else {
			call.Relay.SetLegAPacketHook(nil)
		}
	}()

	prompt := s.resolveGreetingOrTone(ivr.PromptID, "", "ivr_"+ivr.Number, ivr.TTSText, defaultGreeting("ivr", ivr.Name, ivr.Number), 523.25, 600)
	playCtx, playCancel := context.WithCancel(ctx)
	go call.Relay.PlayPCMU(playCtx, prompt, false)
	defer playCancel()

	waitSec := ivr.TimeoutSec
	if waitSec <= 0 {
		waitSec = 10
	}

	var opts map[string]store.IVROption
	_ = json.Unmarshal([]byte(ivr.OptionsJSON), &opts)

	select {
	case d := <-digitCh:
		playCancel()
		if opt, ok := opts[d]; ok {
			call.IVROption = d + " -> " + opt.DestType + ":" + opt.DestID
			return s.routeDestination(ctx, call, fromNum, opt.DestType, opt.DestID, legALocalPort)
		}
		call.IVROption = d + " (invalid)"
	case <-time.After(time.Duration(waitSec) * time.Second):
		playCancel()
		call.IVROption = "timeout"
	case <-ctx.Done():
		playCancel()
		return ctx.Err()
	}

	if ivr.TimeoutDestType != "" && ivr.TimeoutDestID != "" {
		return s.routeDestination(ctx, call, fromNum, ivr.TimeoutDestType, ivr.TimeoutDestID, legALocalPort)
	}
	return nil
}

func (s *Server) executeCallQueue(ctx context.Context, call *ActiveCall, fromNum string, q *store.CallQueue, legALocalPort int) error {
	call.appendRoute("Queue " + q.Number)
	if s.currentConfig().RecordCalls && q.RecordCalls {
		s.ensureRecording(call, true)
	}
	if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
		return err
	}

	s.tracker.enterQueue(call.ID, q.Number, fromNum)
	defer s.tracker.leaveQueue(call.ID)

	// Listen for DTMF '1' so callers can opt into an automated queue callback.
	callbackCh := make(chan struct{}, 1)
	var dtmfDedup media.DTMFDeduplicator
	dtmfPT := byte(101)
	if call.LegAOffer != nil && call.LegAOffer.DTMFPT > 0 {
		dtmfPT = byte(call.LegAOffer.DTMFPT)
	}
	call.Relay.SetLegAPacketHook(func(pkt []byte) {
		if call.Recorder != nil && call.RecordingActive {
			call.Recorder.PushLegA(pkt)
		}
		if d, ok := dtmfDedup.Accept(pkt, dtmfPT); ok && d == "1" {
			select {
			case callbackCh <- struct{}{}:
			default:
			}
		}
	})
	defer func() {
		if call.Recorder != nil && call.RecordingActive {
			call.Relay.SetLegAPacketHook(call.Recorder.PushLegA)
		} else {
			call.Relay.SetLegAPacketHook(nil)
		}
	}()

	moh := s.resolveGreetingOrTone(q.MOHPromptID, "", "queue_"+q.Number, q.TTSText, defaultGreeting("queue", q.Name, q.Number), 392.0, 800)
	mohCtx, mohCancel := context.WithCancel(ctx)
	go call.Relay.PlayPCMU(mohCtx, moh, true)
	defer mohCancel()

	agents := splitCSV(q.Agents)
	maxWait := time.Duration(q.MaxWaitSec) * time.Second
	if maxWait <= 0 {
		maxWait = 120 * time.Second
	}
	deadline := time.Now().Add(maxWait)

	idx := 0
	for len(agents) > 0 && time.Now().Before(deadline) && ctx.Err() == nil {
		select {
		case <-callbackCh:
			mohCancel()
			s.tracker.addCallback(q.Number, fromNum)
			beep := media.GenerateBeepPCMU(880, 300)
			bCtx, bCancel := context.WithTimeout(ctx, 400*time.Millisecond)
			call.Relay.PlayPCMU(bCtx, beep, false)
			bCancel()
			return nil
		default:
		}

		if strings.EqualFold(q.Strategy, "ring_all") {
			var avail []string
			for _, ag := range agents {
				if aExt, err := s.store.GetExtensionByNumber(ag); err == nil {
					fwd := parseExtensionForwarding(aExt)
					if activeStatusRule(aExt, fwd).LogoutQueues {
						continue
					}
				}
				if s.tracker.IsAgentAvailable(ag) {
					avail = append(avail, ag)
				}
			}
			if len(avail) == 0 {
				select {
				case <-callbackCh:
					mohCancel()
					s.tracker.addCallback(q.Number, fromNum)
					return nil
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(2 * time.Second):
				}
				continue
			}
			ringCtx, cancelAll := context.WithTimeout(ctx, 15*time.Second)
			resCh := make(chan string, len(avail))
			for _, ag := range avail {
				agentExt := ag
				s.tracker.SetAgentState(agentExt, AgentOnCall, "")
				go func() {
					if err := s.ringExtension(ringCtx, call, fromNum, agentExt, legALocalPort); err == nil {
						resCh <- agentExt
					} else {
						s.tracker.SetAgentState(agentExt, AgentAvailable, "")
						resCh <- ""
					}
				}()
			}
			for range avail {
				if winner := <-resCh; winner != "" {
					cancelAll()
					mohCancel()
					return nil
				}
			}
			cancelAll()
			select {
			case <-callbackCh:
				mohCancel()
				s.tracker.addCallback(q.Number, fromNum)
				return nil
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
			continue
		}

		agent := agents[idx%len(agents)]
		idx++
		if aExt, err := s.store.GetExtensionByNumber(agent); err == nil {
			fwd := parseExtensionForwarding(aExt)
			if activeStatusRule(aExt, fwd).LogoutQueues {
				continue
			}
		}
		if !s.tracker.IsAgentAvailable(agent) {
			time.Sleep(1 * time.Second)
			continue
		}

		s.tracker.SetAgentState(agent, AgentOnCall, "")
		attemptCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		err := s.ringExtension(attemptCtx, call, fromNum, agent, legALocalPort)
		cancel()
		if err == nil {
			mohCancel()
			return nil
		}
		s.tracker.SetAgentState(agent, AgentAvailable, "")
		select {
		case <-callbackCh:
			mohCancel()
			s.tracker.addCallback(q.Number, fromNum)
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}

	mohCancel()
	if q.OverflowType != "" && q.OverflowID != "" {
		return s.routeDestination(ctx, call, fromNum, q.OverflowType, q.OverflowID, legALocalPort)
	}
	return fmt.Errorf("call queue %s max wait exceeded", q.Number)
}

func (s *Server) executeVoicemail(ctx context.Context, call *ActiveCall, fromNum string, boxID int64, legALocalPort int) error {
	if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
		return err
	}

	if box, bErr := s.store.GetVoicemailBox(boxID); bErr == nil {
		var promptID *int64
		gPath := box.GreetingPath
		if box.GreetingMode == "prompt" && box.GreetingPromptID != nil && *box.GreetingPromptID > 0 {
			promptID = box.GreetingPromptID
			gPath = ""
		}
		if greeting := s.resolveGreetingOrTone(promptID, gPath, fmt.Sprintf("vm_%d", boxID), box.TTSText, defaultGreeting("voicemail", box.Name, ""), 0, 0); len(greeting) > 0 {
			gCtx, gCancel := context.WithTimeout(ctx, 20*time.Second)
			call.Relay.PlayPCMU(gCtx, greeting, false)
			gCancel()
		}
	}

	// Play short beep to signal recording start.
	beep := media.GenerateBeepPCMU(880, 400)
	beepCtx, beepCancel := context.WithTimeout(ctx, 500*time.Millisecond)
	call.Relay.PlayPCMU(beepCtx, beep, false)
	beepCancel()

	var mu sync.Mutex
	var pcmSamples []int16
	start := time.Now()

	call.Relay.SetLegAPacketHook(func(pkt []byte) {
		pt, payload, ok := media.RTPPayload(pkt)
		if !ok {
			return
		}
		decoded, decOK := media.DecodeAudioPayload(pt, payload)
		if !decOK {
			return
		}
		mu.Lock()
		pcmSamples = append(pcmSamples, decoded...)
		mu.Unlock()
	})
	defer call.Relay.SetLegAPacketHook(nil)

	select {
	case <-ctx.Done():
	case <-time.After(60 * time.Second):
	}

	mu.Lock()
	samples := pcmSamples
	mu.Unlock()

	if len(samples) > 0 && boxID > 0 {
		dir := filepath.Join("voicemail", strconv.FormatInt(boxID, 10))
		_ = os.MkdirAll(dir, 0o755)
		filePath := filepath.Join(dir, fmt.Sprintf("%d.wav", time.Now().Unix()))
		if err := writeWAV16(filePath, 8000, samples); err != nil {
			log.Printf("voicemail: write wav failed: %v", err)
		} else {
			dur := int(time.Since(start).Seconds())
			storedPath := filePath
			s3Key := ""
			s3URL := ""
			s3Client := s.currentS3()
			cfg := s.currentConfig()
			if s3Client != nil && s3Client.Enabled() {
				now := time.Now()
				key := fmt.Sprintf("voicemail/%d/%s_%s_%s.wav",
					boxID,
					now.Format("20060102"),
					now.Format("150405"),
					sanitizeS3Part(fromNum),
				)
				if upErr := s3Client.PutFile(context.Background(), key, filePath, "audio/wav"); upErr == nil {
					s3Key = key
					s3URL = s3Client.ObjectURL(key)
					storedPath = ""
				} else {
					log.Printf("voicemail: s3 upload failed (box=%d): %v", boxID, upErr)
					s.store.InsertEventLog("error", "s3", fmt.Sprintf("Voicemail upload failed (box=%d): %v", boxID, upErr))
				}
			}
			transcript := ""
			sttCfg := notify.STTConfig{
				URL:    cfg.STTURL,
				APIKey: cfg.STTAPIKey,
				Model:  cfg.STTModel,
			}
			if sttCfg.Enabled() {
				tCtx, tCancel := context.WithTimeout(context.Background(), 20*time.Second)
				if tr, tErr := notify.TranscribeWAV(tCtx, sttCfg, filePath); tErr == nil {
					transcript = tr
				} else {
					log.Printf("voicemail: stt failed (box=%d): %v", boxID, tErr)
				}
				tCancel()
			}
			msgID, _ := s.store.InsertVoicemailMessage(store.VoicemailMessage{
				BoxID:       boxID,
				FromNumber:  fromNum,
				FilePath:    storedPath,
				S3Key:       s3Key,
				S3URL:       s3URL,
				Transcript:  transcript,
				DurationSec: dur,
			})
			log.Printf("voicemail: saved %ds message for box %d from %s", dur, boxID, fromNum)
			if box, bErr := s.store.GetVoicemailBox(boxID); bErr == nil {
				emailMode := box.EmailMode
				if emailMode == "" {
					emailMode = "attach_delete"
				}
				if box.EmailTo != "" && emailMode != "none" {
					smtpCfg := notify.SMTPConfig{
						Host: cfg.SMTPHost,
						Port: cfg.SMTPPort,
						User: cfg.SMTPUser,
						Pass: cfg.SMTPPass,
						From: cfg.SMTPFrom,
					}
					subj := fmt.Sprintf("New Voicemail from %s", fromNum)
					body := fmt.Sprintf("You received a %ds voicemail in %s from %s.", dur, box.Name, fromNum)
					if transcript != "" {
						body += "\n\nTranscript:\n" + transcript
					}
					if tpls, tErr := s.store.ListEmailTemplates(); tErr == nil {
						for _, t := range tpls {
							if strings.EqualFold(t.EventType, "voicemail") {
								repl := strings.NewReplacer(
									"{{from}}", fromNum,
									"{{box}}", box.Name,
									"{{duration}}", strconv.Itoa(dur),
									"{{transcript}}", transcript,
									"{{date}}", time.Now().Format(time.RFC1123),
								)
								if strings.TrimSpace(t.Subject) != "" {
									subj = repl.Replace(t.Subject)
								}
								if strings.TrimSpace(t.Body) != "" {
									body = repl.Replace(t.Body)
								}
								break
							}
						}
					}
					attachPath := filePath
					if emailMode == "notify_only" {
						attachPath = ""
					}
					go func(removeLocal, deleteAfterSend bool, id int64) {
						sendErr := notify.SendVoicemailEmail(smtpCfg, box.EmailTo, subj, body, attachPath)
						if sendErr != nil {
							log.Printf("voicemail: smtp send failed: %v", sendErr)
						} else if deleteAfterSend && smtpCfg.Enabled() && id > 0 {
							_ = s.store.DeleteVoicemailMessage(id, boxID)
						}
						if removeLocal {
							_ = os.Remove(filePath)
						}
					}(s3Key != "", emailMode == "attach_delete", msgID)
				} else if s3Key != "" {
					_ = os.Remove(filePath)
				}
				// Update MWI lamps for any extensions using this voicemail box.
				if s.blf != nil {
					msgs, _ := s.store.ListVoicemailMessages(boxID)
					unheard, heard := 0, 0
					for _, m := range msgs {
						if m.Heard {
							heard++
						} else {
							unheard++
						}
					}
					if exts, eErr := s.store.ListExtensions(); eErr == nil {
						for _, e := range exts {
							if e.VoicemailBoxID != nil && *e.VoicemailBoxID == boxID {
								s.blf.PublishMWI(e.Number, unheard, heard)
							}
						}
					}
				}
			}
		}
	}
	return nil
}

func sanitizeS3Part(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

func parseExtensionForwarding(ext *store.Extension) store.ExtensionForwardingConfig {
	cfg := store.ExtensionForwardingConfig{
		Available: store.ExtensionStatusRule{
			NoAnswerTimeout:  20,
			NoAnswerExtDest:  "voicemail",
			NoAnswerIntDest:  "same",
			BusyExtDest:      "voicemail",
			BusyIntDest:      "same",
			AcceptRingGroups: true,
		},
		Away: store.ExtensionStatusRule{
			ExtDest:          "voicemail",
			IntDest:          "same",
			AcceptRingGroups: true,
		},
		DND: store.ExtensionStatusRule{
			ExtDest:          "voicemail",
			IntDest:          "same",
			AcceptRingGroups: false,
		},
	}
	if ext != nil && strings.TrimSpace(ext.ForwardingJSON) != "" {
		_ = json.Unmarshal([]byte(ext.ForwardingJSON), &cfg)
		if cfg.Available.NoAnswerTimeout <= 0 {
			cfg.Available.NoAnswerTimeout = 20
		}
	}
	return cfg
}

func activeStatusRule(ext *store.Extension, cfg store.ExtensionForwardingConfig) store.ExtensionStatusRule {
	if ext == nil {
		return cfg.Available
	}
	switch ext.PresenceStatus {
	case "away", "lunch":
		return cfg.Away
	case "dnd", "business_trip":
		return cfg.DND
	default:
		return cfg.Available
	}
}

func (s *Server) isExtensionInOfficeHours(ext *store.Extension, now time.Time) bool {
	var sched store.ExtensionScheduleConfig
	if ext != nil && strings.TrimSpace(ext.ScheduleJSON) != "" {
		_ = json.Unmarshal([]byte(ext.ScheduleJSON), &sched)
	}
	if sched.Mode == "specific" && len(sched.Days) > 0 {
		return evaluateScheduleDays(sched.Days, now) == "open"
	}
	if ext != nil && ext.LocationID != nil && *ext.LocationID > 0 {
		if loc, err := s.store.GetLocationByID(*ext.LocationID); err == nil && loc != nil {
			return evaluateLocationState(loc, now) == "open"
		}
	}
	// Default office hours: Mon-Fri 08:00-17:00
	wd := now.Weekday()
	if wd == time.Saturday || wd == time.Sunday {
		return false
	}
	cur := now.Format("15:04")
	return cur >= "08:00" && cur <= "17:00"
}

func evaluateScheduleDays(days map[string]store.DaySchedule, now time.Time) string {
	dayKey := strings.ToLower(now.Weekday().String()[:3])
	d, ok := days[dayKey]
	if !ok || !d.Enabled {
		return "closed"
	}
	cur := now.Format("15:04")
	if (d.Open != "" && cur < d.Open) || (d.Close != "" && cur > d.Close) {
		return "closed"
	}
	if d.BreakOpen != "" && d.BreakClose != "" && cur >= d.BreakOpen && cur <= d.BreakClose {
		return "break"
	}
	return "open"
}

func evaluateLocationState(loc *store.Location, now time.Time) string {
	if loc == nil {
		return "open"
	}
	if loc.Timezone != "" {
		if tz, err := time.LoadLocation(loc.Timezone); err == nil {
			now = now.In(tz)
		}
	}
	if strings.TrimSpace(loc.HolidaysJSON) != "" {
		var holidays []store.LocationHoliday
		if json.Unmarshal([]byte(loc.HolidaysJSON), &holidays) == nil {
			for _, h := range holidays {
				if holidayMatchesDate(h, now) {
					return "holiday"
				}
			}
		}
	}
	if strings.TrimSpace(loc.ScheduleJSON) != "" {
		var sched store.ExtensionScheduleConfig
		if json.Unmarshal([]byte(loc.ScheduleJSON), &sched) == nil && len(sched.Days) > 0 {
			return evaluateScheduleDays(sched.Days, now)
		}
	}
	wd := now.Weekday()
	if wd == time.Saturday || wd == time.Sunday {
		return "closed"
	}
	cur := now.Format("15:04")
	if cur >= "08:00" && cur <= "17:00" {
		return "open"
	}
	return "closed"
}

func holidayMatchesDate(h store.LocationHoliday, t time.Time) bool {
	switch h.Type {
	case "yearly_date":
		m, d := h.Month, h.Day
		if (m == 0 || d == 0) && len(strings.TrimSpace(h.Date)) >= 10 {
			if parsed, err := time.Parse("2006-01-02", strings.TrimSpace(h.Date)); err == nil {
				m = int(parsed.Month())
				d = parsed.Day()
			}
		}
		return int(t.Month()) == m && t.Day() == d
	case "yearly_nth":
		if int(t.Month()) != h.Month || int(t.Weekday()) != h.Weekday {
			return false
		}
		if h.Nth == -1 {
			return t.AddDate(0, 0, 7).Month() != t.Month()
		}
		if h.Nth >= 1 && h.Nth <= 5 {
			return ((t.Day()-1)/7 + 1) == h.Nth
		}
		return false
	default: // "once" or legacy
		return strings.TrimSpace(h.Date) == t.Format("2006-01-02")
	}
}

func (s *Server) executeLocationRoute(ctx context.Context, call *ActiveCall, fromNum string, loc *store.Location, legALocalPort int) error {
	state := evaluateLocationState(loc, time.Now())
	call.appendRoute(fmt.Sprintf("Location %s (%s)", loc.Name, state))
	if loc.ID > 0 {
		call.LocationID = loc.ID
		call.LocationName = loc.Name
	}
	if strings.TrimSpace(loc.Name) != "" {
		call.CallerDisplayPrefix = loc.Name
	}
	var rcfg store.LocationRoutingConfig
	if strings.TrimSpace(loc.RoutingJSON) != "" {
		_ = json.Unmarshal([]byte(loc.RoutingJSON), &rcfg)
	}
	var dc store.LocationDestConfig
	switch state {
	case "holiday":
		dc = rcfg.Holiday
	case "break":
		dc = rcfg.Break
	case "closed":
		dc = rcfg.Closed
	default:
		dc = rcfg.Open
	}
	if dc.PlayAnnouncement && ((dc.PromptID != nil && *dc.PromptID > 0) || strings.TrimSpace(dc.TTSText) != "") {
		if err := s.answerLegAForPBXMedia(call, legALocalPort); err == nil {
			if pcmu := s.resolveGreetingOrTone(dc.PromptID, "", fmt.Sprintf("loc_%d_%s", loc.ID, state), dc.TTSText, "", 0, 0); len(pcmu) > 0 {
				pCtx, pCancel := context.WithTimeout(ctx, 20*time.Second)
				call.Relay.PlayPCMU(pCtx, pcmu, false)
				pCancel()
			}
		}
	}
	switch dc.DestType {
	case "", "hangup":
		return fmt.Errorf("location %s (%s) ended call", loc.Name, state)
	case "receptionist":
		if loc.ReceptionistType == "" || loc.ReceptionistID == "" {
			return fmt.Errorf("location %s has no receptionist configured", loc.Name)
		}
		return s.routeDestination(ctx, call, fromNum, loc.ReceptionistType, loc.ReceptionistID, legALocalPort)
	case "external":
		return s.connectLegB(ctx, call, fromNum, dc.DestID, legALocalPort)
	default:
		return s.routeDestination(ctx, call, fromNum, dc.DestType, dc.DestID, legALocalPort)
	}
}

func (s *Server) exceptionTimeMatches(ex store.CallExceptionRule, ext *store.Extension, now time.Time) bool {
	switch ex.During {
	case "", "all_day":
		return true
	case "office_hours":
		return s.isExtensionInOfficeHours(ext, now)
	case "out_of_office":
		return !s.isExtensionInOfficeHours(ext, now)
	case "specific_hours":
		cur := now.Format("15:04")
		if ex.StartTime != "" && cur < ex.StartTime {
			return false
		}
		if ex.EndTime != "" && cur > ex.EndTime {
			return false
		}
		return true
	default:
		return false
	}
}

func (s *Server) routeExtensionForwardTarget(ctx context.Context, call *ActiveCall, fromNum string, ext *store.Extension, destType, destTarget string, legALocalPort int) error {
	switch destType {
	case "voicemail":
		if ext.VoicemailEnabled && ext.VoicemailBoxID != nil && *ext.VoicemailBoxID > 0 {
			return s.executeVoicemail(ctx, call, fromNum, *ext.VoicemailBoxID, legALocalPort)
		}
		return fmt.Errorf("voicemail disabled for extension %s", ext.Number)
	case "extension":
		if destTarget != "" && destTarget != ext.Number {
			return s.connectLegB(ctx, call, fromNum, destTarget, legALocalPort)
		}
	case "mobile":
		if ext.MobileNumber != "" {
			return s.connectLegB(ctx, call, fromNum, ext.MobileNumber, legALocalPort)
		}
	case "external":
		if destTarget != "" {
			return s.connectLegB(ctx, call, fromNum, destTarget, legALocalPort)
		}
	case "busy":
		return fmt.Errorf("extension %s busy/rejected", ext.Number)
	}
	return fmt.Errorf("extension %s unavailable", ext.Number)
}

func resolveExtOrIntTarget(isExternal bool, extDest, extTarget, intDest, intTarget string) (string, string) {
	if isExternal || intDest == "" || intDest == "same" {
		return extDest, extTarget
	}
	return intDest, intTarget
}

func (s *Server) routeToExtension(ctx context.Context, call *ActiveCall, fromNum string, destExt *store.Extension, legALocalPort int) error {
	fwd := parseExtensionForwarding(destExt)
	now := time.Now()
	for _, ex := range fwd.Exceptions {
		if ex.CallerPattern != "" && matchPattern(ex.CallerPattern, fromNum) && s.exceptionTimeMatches(ex, destExt, now) {
			return s.routeExtensionForwardTarget(ctx, call, fromNum, destExt, ex.DestType, ex.DestTarget, legALocalPort)
		}
	}

	isExternal := call.Direction == "inbound" || len(fromNum) > 4
	switch destExt.PresenceStatus {
	case "away", "lunch":
		dt, dtar := resolveExtOrIntTarget(isExternal, fwd.Away.ExtDest, fwd.Away.ExtTarget, fwd.Away.IntDest, fwd.Away.IntTarget)
		return s.routeExtensionForwardTarget(ctx, call, fromNum, destExt, dt, dtar, legALocalPort)
	case "dnd", "business_trip":
		if destExt.ForwardBusy != "" && fwd.DND.ExtDest == "" {
			return s.connectLegB(ctx, call, fromNum, destExt.ForwardBusy, legALocalPort)
		}
		dt, dtar := resolveExtOrIntTarget(isExternal, fwd.DND.ExtDest, fwd.DND.ExtTarget, fwd.DND.IntDest, fwd.DND.IntTarget)
		return s.routeExtensionForwardTarget(ctx, call, fromNum, destExt, dt, dtar, legALocalPort)
	}

	timeout := time.Duration(fwd.Available.NoAnswerTimeout) * time.Second
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	ringCtx, ringCancel := context.WithTimeout(ctx, timeout)
	defer ringCancel()

	var err error
	if fwd.Available.RingMobile && destExt.MobileNumber != "" {
		resCh := make(chan error, 2)
		go func() { resCh <- s.ringExtension(ringCtx, call, fromNum, destExt.Number, legALocalPort) }()
		go func() { resCh <- s.connectLegB(ringCtx, call, fromNum, destExt.MobileNumber, legALocalPort) }()
		err = <-resCh
		if err != nil {
			err = <-resCh
		}
		if err == nil {
			ringCancel()
		}
	} else {
		err = s.ringExtension(ringCtx, call, fromNum, destExt.Number, legALocalPort)
	}

	if err != nil && ctx.Err() == nil {
		if destExt.ForwardNoAnswer != "" && fwd.Available.NoAnswerExtDest == "" {
			return s.connectLegB(ctx, call, fromNum, destExt.ForwardNoAnswer, legALocalPort)
		}
		dt, dtar := resolveExtOrIntTarget(isExternal, fwd.Available.NoAnswerExtDest, fwd.Available.NoAnswerExtTarget, fwd.Available.NoAnswerIntDest, fwd.Available.NoAnswerIntTarget)
		if dt != "" {
			return s.routeExtensionForwardTarget(ctx, call, fromNum, destExt, dt, dtar, legALocalPort)
		}
		if destExt.VoicemailEnabled && destExt.VoicemailBoxID != nil && *destExt.VoicemailBoxID > 0 {
			return s.executeVoicemail(ctx, call, fromNum, *destExt.VoicemailBoxID, legALocalPort)
		}
	}
	return err
}

func writeWAV16(path string, sampleRate uint32, samples []int16) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	dataSize := uint32(len(samples) * 2)
	var hdr [44]byte
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], 36+dataSize)
	copy(hdr[8:12], "WAVEfmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(hdr[22:24], 1) // mono
	binary.LittleEndian.PutUint32(hdr[24:28], sampleRate)
	binary.LittleEndian.PutUint32(hdr[28:32], sampleRate*2)
	binary.LittleEndian.PutUint16(hdr[32:34], 2)
	binary.LittleEndian.PutUint16(hdr[34:36], 16)
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], dataSize)

	if _, err := f.Write(hdr[:]); err != nil {
		return err
	}
	buf := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(buf[i*2:i*2+2], uint16(s))
	}
	_, err = f.Write(buf)
	return err
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}
