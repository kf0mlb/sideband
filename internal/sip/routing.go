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
		sdpA := media.BuildSDPAudioWithCodecs(s.advertiseIP(), legALocalPort, time.Now().Unix(), s.cfg.Codecs)
		return call.LegAServer.RespondSDP(sdpA)
	}
	return nil
}

func (s *Server) loadPromptOrTone(promptID *int64, freqHz float64, ms int) []byte {
	if promptID != nil && *promptID > 0 {
		if p, err := s.store.GetAudioPrompt(*promptID); err == nil {
			if pcmu, loadErr := media.LoadWAVAsPCMU(p.FilePath); loadErr == nil {
				return pcmu
			}
		}
	}
	return media.GenerateBeepPCMU(freqHz, ms)
}

func (s *Server) executeRingGroup(ctx context.Context, call *ActiveCall, fromNum string, rg *store.RingGroup, legALocalPort int) error {
	members := splitCSV(rg.Members)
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
	if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
		return err
	}

	digitCh := make(chan string, 4)
	call.Relay.SetLegAPacketHook(func(pkt []byte) {
		if d, end, ok := media.ParseRFC2833DTMF(pkt); ok && end {
			select {
			case digitCh <- d:
			default:
			}
		}
	})
	defer call.Relay.SetLegAPacketHook(nil)

	prompt := s.loadPromptOrTone(ivr.PromptID, 523.25, 600)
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
			return s.routeDestination(ctx, call, fromNum, opt.DestType, opt.DestID, legALocalPort)
		}
	case <-time.After(time.Duration(waitSec) * time.Second):
		playCancel()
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
	if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
		return err
	}

	s.tracker.enterQueue(call.ID, q.Number, fromNum)
	defer s.tracker.leaveQueue(call.ID)

	// Listen for DTMF '1' so callers can opt into an automated queue callback.
	callbackCh := make(chan struct{}, 1)
	call.Relay.SetLegAPacketHook(func(pkt []byte) {
		if d, end, ok := media.ParseRFC2833DTMF(pkt); ok && end && d == "1" {
			select {
			case callbackCh <- struct{}{}:
			default:
			}
		}
	})
	defer call.Relay.SetLegAPacketHook(nil)

	moh := s.loadPromptOrTone(q.MOHPromptID, 392.0, 800)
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

		agent := agents[idx%len(agents)]
		idx++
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

	// Play short beep to signal recording start.
	beep := media.GenerateBeepPCMU(880, 400)
	beepCtx, beepCancel := context.WithTimeout(ctx, 500*time.Millisecond)
	call.Relay.PlayPCMU(beepCtx, beep, false)
	beepCancel()

	var mu sync.Mutex
	var pcmSamples []int16
	start := time.Now()

	call.Relay.SetLegAPacketHook(func(pkt []byte) {
		if len(pkt) <= 12 {
			return
		}
		pt := pkt[1] & 0x7F
		if pt != 0 { // record PCMU payload
			return
		}
		mu.Lock()
		for _, b := range pkt[12:] {
			pcmSamples = append(pcmSamples, media.ULawToLinear16(b))
		}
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
			_, _ = s.store.InsertVoicemailMessage(store.VoicemailMessage{
				BoxID:       boxID,
				FromNumber:  fromNum,
				FilePath:    filePath,
				DurationSec: dur,
			})
			log.Printf("voicemail: saved %ds message for box %d from %s", dur, boxID, fromNum)
			if box, bErr := s.store.GetVoicemailBox(boxID); bErr == nil {
				// Send SMTP email with WAV attachment if configured.
				if box.EmailTo != "" {
					smtpCfg := notify.SMTPConfig{
						Host: s.cfg.SMTPHost,
						Port: s.cfg.SMTPPort,
						User: s.cfg.SMTPUser,
						Pass: s.cfg.SMTPPass,
						From: s.cfg.SMTPFrom,
					}
					subj := fmt.Sprintf("New Voicemail from %s", fromNum)
					body := fmt.Sprintf("You received a %ds voicemail in %s from %s.", dur, box.Name, fromNum)
					go func() {
						if err := notify.SendVoicemailEmail(smtpCfg, box.EmailTo, subj, body, filePath); err != nil {
							log.Printf("voicemail: smtp send failed: %v", err)
						}
					}()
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
