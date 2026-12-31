package webrtc

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"

	"sideband/internal/media"
	"sideband/internal/store"
)

// CallRouter bridges WebRTC calls into the B2BUA call engine without circular imports.
type CallRouter interface {
	DialFromWebRTC(ctx context.Context, fromExt, target, fromDID string, relay *media.RelaySession, onHangup func()) (callID string, err error)
	HangupCall(callID string)
	RegisterWebRTC(ext string, isConnected bool)
	ToggleCallRecording(callID string, start bool) (active bool, locked bool, err error)
	GetCallRecordingState(callID string) (enabled bool, active bool, locked bool)
}

// SignalMessage is the lightweight JSON-over-WebSocket protocol for the browser softphone.
type SignalMessage struct {
	Type             string                   `json:"type"`
	Extension        string                   `json:"extension,omitempty"`
	Secret           string                   `json:"secret,omitempty"`
	Target           string                   `json:"target,omitempty"`
	FromDID          string                   `json:"from_did,omitempty"`
	DIDs             []store.DID              `json:"dids,omitempty"`
	CallID           string                   `json:"call_id,omitempty"`
	From             string                   `json:"from,omitempty"`
	SDP              string                   `json:"sdp,omitempty"`
	Candidate        *webrtc.ICECandidateInit `json:"candidate,omitempty"`
	Digit            string                   `json:"digit,omitempty"`
	Error            string                   `json:"error,omitempty"`
	RecordStart      bool                     `json:"record_start,omitempty"`
	RecordingEnabled bool                     `json:"recording_enabled,omitempty"`
	RecordingActive  bool                     `json:"recording_active,omitempty"`
	RecordingLocked  bool                     `json:"recording_locked,omitempty"`
}

type clientConn struct {
	wsMu     sync.Mutex
	ws       *websocket.Conn
	sendFn   func(SignalMessage) error
	clientIP string

	mu                 sync.Mutex
	ext                string
	pc                 *webrtc.PeerConnection
	callID             string
	relay              *media.RelaySession
	isLegA             bool
	answerSent         bool
	connectedSent      bool
	pendingConnectedID string
	dtmfSSRC           uint32
	dtmfSeq            uint16
	dtmfTS             uint32
	pendingAnswer      chan string
	pendingReject      chan struct{}
	remoteDescSet      bool
	pendingICE         []webrtc.ICECandidateInit
}

func (c *clientConn) send(msg SignalMessage) error {
	c.wsMu.Lock()
	defer c.wsMu.Unlock()
	if c.sendFn != nil {
		return c.sendFn(msg)
	}
	return c.ws.WriteJSON(msg)
}

type wsAuthAttempt struct {
	failures  int
	windowEnd time.Time
}

type wsAuthLimiter struct {
	mu       sync.Mutex
	maxFails int
	window   time.Duration
	attempts map[string]*wsAuthAttempt
}

func newWSAuthLimiter(maxFails int, window time.Duration) *wsAuthLimiter {
	return &wsAuthLimiter{
		maxFails: maxFails,
		window:   window,
		attempts: make(map[string]*wsAuthAttempt),
	}
}

func (l *wsAuthLimiter) isBlocked(ip string) bool {
	if l == nil || ip == "" {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.attempts[ip]
	if !ok {
		return false
	}
	if time.Now().After(st.windowEnd) {
		delete(l.attempts, ip)
		return false
	}
	return st.failures >= l.maxFails
}

func (l *wsAuthLimiter) recordFailure(ip string) {
	if l == nil || ip == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	st, ok := l.attempts[ip]
	if !ok || now.After(st.windowEnd) {
		l.attempts[ip] = &wsAuthAttempt{failures: 1, windowEnd: now.Add(l.window)}
		return
	}
	st.failures++
}

func (l *wsAuthLimiter) clear(ip string) {
	if l == nil || ip == "" {
		return
	}
	l.mu.Lock()
	delete(l.attempts, ip)
	l.mu.Unlock()
}

// Hub manages connected browser WebRTC softphone clients.
type Hub struct {
	store    *store.Store
	pool     *media.PortPool
	router   CallRouter
	iceURLs  []string
	turnUser string
	turnPass string
	limiter  *wsAuthLimiter

	mu      sync.RWMutex
	clients map[string]*clientConn // keyed by extension number

	upgrader websocket.Upgrader
}

// NewHub creates a WebRTC signaling hub.
func NewHub(st *store.Store, pool *media.PortPool, iceURLs []string, turnUser, turnPass string) *Hub {
	return &Hub{
		store:    st,
		pool:     pool,
		iceURLs:  iceURLs,
		turnUser: turnUser,
		turnPass: turnPass,
		limiter:  newWSAuthLimiter(10, 5*time.Minute),
		clients:  make(map[string]*clientConn),
		upgrader: websocket.Upgrader{
			CheckOrigin: checkWSOrigin,
		},
	}
}

func checkWSOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	h := strings.ToLower(u.Hostname())
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// SetRouter wires the B2BUA CallRouter after initialization.
func (h *Hub) SetRouter(r CallRouter) {
	h.router = r
}

// IsConnected returns true if a WebRTC browser softphone is active for the extension.
func (h *Hub) IsConnected(ext string) bool {
	h.mu.RLock()
	_, ok := h.clients[ext]
	h.mu.RUnlock()
	return ok
}

// HandleWS upgrades an HTTP request to a WebRTC softphone signaling WebSocket.
func (h *Hub) HandleWS(w http.ResponseWriter, r *http.Request) {
	ws, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	clientIP := r.RemoteAddr
	if host, _, splitErr := net.SplitHostPort(clientIP); splitErr == nil {
		clientIP = host
	}
	client := &clientConn{ws: ws, clientIP: clientIP}
	_ = ws.SetReadDeadline(time.Now().Add(65 * time.Second))
	ws.SetPongHandler(func(string) error {
		return ws.SetReadDeadline(time.Now().Add(65 * time.Second))
	})

	stopPing := make(chan struct{})
	go func() {
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				client.wsMu.Lock()
				err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
				client.wsMu.Unlock()
				if err != nil {
					return
				}
			case <-stopPing:
				return
			}
		}
	}()

	defer func() {
		close(stopPing)
		h.cleanupClient(client)
		_ = ws.Close()
	}()

	for {
		var msg SignalMessage
		if err := ws.ReadJSON(&msg); err != nil {
			return
		}
		_ = ws.SetReadDeadline(time.Now().Add(65 * time.Second))
		h.handleMessage(client, msg)
	}
}

func (h *Hub) handleMessage(c *clientConn, msg SignalMessage) {
	switch msg.Type {
	case "register":
		if h.limiter.isBlocked(c.clientIP) {
			_ = c.send(SignalMessage{Type: "error", Error: "too many failed attempts, please wait"})
			return
		}
		ext, err := h.store.GetExtensionByNumber(msg.Extension)
		if err != nil || !ext.Enabled || subtle.ConstantTimeCompare([]byte(ext.SIPSecret), []byte(msg.Secret)) != 1 {
			h.limiter.recordFailure(c.clientIP)
			_ = c.send(SignalMessage{Type: "error", Error: "invalid extension or secret"})
			return
		}
		h.limiter.clear(c.clientIP)
		c.mu.Lock()
		c.ext = ext.Number
		c.mu.Unlock()
		h.mu.Lock()
		if old, exists := h.clients[ext.Number]; exists && old != c {
			_ = old.ws.Close()
		}
		h.clients[ext.Number] = c
		h.mu.Unlock()
		if h.router != nil {
			h.router.RegisterWebRTC(ext.Number, true)
		}
		dids, _ := h.store.ListDIDsForExtension(ext.Number)
		_ = c.send(SignalMessage{Type: "registered", Extension: ext.Number, DIDs: dids})

	case "call":
		c.mu.Lock()
		ext := c.ext
		c.mu.Unlock()
		if ext == "" || h.router == nil {
			_ = c.send(SignalMessage{Type: "error", Error: "not registered"})
			return
		}
		go h.startOutboundWebRTCCall(c, ext, msg.Target, msg.FromDID, msg.SDP)

	case "answer":
		c.mu.Lock()
		ch := c.pendingAnswer
		c.mu.Unlock()
		if ch != nil {
			select {
			case ch <- msg.SDP:
			default:
			}
		}

	case "reject":
		c.mu.Lock()
		ch := c.pendingReject
		c.mu.Unlock()
		if ch != nil {
			select {
			case ch <- struct{}{}:
			default:
			}
		}

	case "ice_candidate":
		if msg.Candidate != nil {
			c.mu.Lock()
			pc := c.pc
			ready := c.remoteDescSet
			if pc == nil || !ready {
				c.pendingICE = append(c.pendingICE, *msg.Candidate)
				c.mu.Unlock()
			} else {
				c.mu.Unlock()
				_ = pc.AddICECandidate(*msg.Candidate)
			}
		}

	case "hangup":
		c.mu.Lock()
		callID := c.callID
		c.mu.Unlock()
		if callID != "" && h.router != nil {
			h.router.HangupCall(callID)
		}
		h.closePeerConnection(c)

	case "dtmf":
		digit := strings.TrimSpace(msg.Digit)
		if len(digit) != 1 {
			return
		}
		c.mu.Lock()
		relay := c.relay
		isLegA := c.isLegA
		if relay == nil {
			c.mu.Unlock()
			return
		}
		if c.dtmfSSRC == 0 {
			c.dtmfSSRC = media.RandomRTPSSRC()
		}
		c.dtmfTS += 1600
		pkts, nextSeq, ok := media.BuildRFC4733DTMFPackets(digit, 101, c.dtmfSSRC, c.dtmfSeq, c.dtmfTS)
		if ok {
			c.dtmfSeq = nextSeq
		}
		c.mu.Unlock()
		if !ok {
			return
		}
		for _, pkt := range pkts {
			relay.PushFromWebRTC(isLegA, pkt)
		}

	case "record_toggle":
		c.mu.Lock()
		callID := c.callID
		c.mu.Unlock()
		if callID == "" || h.router == nil {
			_ = c.send(SignalMessage{Type: "error", Error: "no active call"})
			return
		}
		active, locked, err := h.router.ToggleCallRecording(callID, msg.RecordStart)
		errStr := ""
		if err != nil {
			errStr = err.Error()
		}
		_ = c.send(SignalMessage{
			Type:             "recording_state",
			CallID:           callID,
			RecordingEnabled: err == nil || locked,
			RecordingActive:  active,
			RecordingLocked:  locked,
			Error:            errStr,
		})
	}
}

func (h *Hub) newPeerConnection(c *clientConn, relay *media.RelaySession, isLegA bool) (*webrtc.PeerConnection, error) {
	m := &webrtc.MediaEngine{}
	// Pure-Go G.711 PCMU/PCMA for Windows dev compatibility; Opus cgo bridge plugs in on Linux.
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000},
		PayloadType:        0,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMA, ClockRate: 8000},
		PayloadType:        8,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	if media.OpusAvailable() {
		if err := m.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2},
			PayloadType:        111,
		}, webrtc.RTPCodecTypeAudio); err != nil {
			return nil, err
		}
	}

	api := webrtc.NewAPI(webrtc.WithMediaEngine(m))
	cfg := webrtc.Configuration{}
	if len(h.iceURLs) > 0 {
		cfg.ICEServers = []webrtc.ICEServer{{
			URLs:           h.iceURLs,
			Username:       h.turnUser,
			Credential:     h.turnPass,
			CredentialType: webrtc.ICECredentialTypePassword,
		}}
	}

	pc, err := api.NewPeerConnection(cfg)
	if err != nil {
		return nil, err
	}

	localTrack, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000},
		"audio", "sideband",
	)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	if _, err := pc.AddTrack(localTrack); err != nil {
		_ = pc.Close()
		return nil, err
	}

	writeFn := func(raw []byte) error {
		_, err := localTrack.Write(raw)
		return err
	}
	if isLegA {
		relay.AttachWebRTCLegA(writeFn)
	} else {
		relay.AttachWebRTCLegB(writeFn)
	}

	pc.OnTrack(func(remote *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) {
		buf := make([]byte, 1500)
		for {
			n, _, readErr := remote.Read(buf)
			if readErr != nil {
				return
			}
			relay.PushFromWebRTC(isLegA, buf[:n])
		}
	})

	pc.OnICECandidate(func(cand *webrtc.ICECandidate) {
		if cand == nil {
			return
		}
		init := cand.ToJSON()
		_ = c.send(SignalMessage{Type: "ice_candidate", Candidate: &init})
	})

	c.mu.Lock()
	c.pc = pc
	c.relay = relay
	c.isLegA = isLegA
	c.answerSent = false
	c.connectedSent = false
	c.pendingConnectedID = ""
	c.dtmfSSRC = 0
	c.dtmfSeq = 0
	c.dtmfTS = 0
	c.remoteDescSet = false
	c.pendingICE = nil
	c.mu.Unlock()
	return pc, nil
}

func (h *Hub) flushPendingICE(c *clientConn, pc *webrtc.PeerConnection) {
	c.mu.Lock()
	c.remoteDescSet = true
	queued := c.pendingICE
	c.pendingICE = nil
	c.mu.Unlock()
	for _, cand := range queued {
		_ = pc.AddICECandidate(cand)
	}
}

func (h *Hub) startOutboundWebRTCCall(c *clientConn, fromExt, target, fromDID, offerSDP string) {
	relay := media.NewRelaySession(h.pool)
	pc, err := h.newPeerConnection(c, relay, true)
	if err != nil {
		_ = c.send(SignalMessage{Type: "error", Error: err.Error()})
		relay.Close()
		return
	}

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  offerSDP,
	}); err != nil {
		_ = c.send(SignalMessage{Type: "error", Error: fmt.Sprintf("bad sdp offer: %v", err)})
		h.closePeerConnection(c)
		return
	}
	h.flushPendingICE(c, pc)

	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		_ = c.send(SignalMessage{Type: "error", Error: err.Error()})
		h.closePeerConnection(c)
		return
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		_ = c.send(SignalMessage{Type: "error", Error: err.Error()})
		h.closePeerConnection(c)
		return
	}

	callID, err := h.router.DialFromWebRTC(context.Background(), fromExt, target, fromDID, relay, func() {
		c.mu.Lock()
		cid := c.callID
		c.mu.Unlock()
		_ = c.send(SignalMessage{Type: "hangup", CallID: cid})
		h.closePeerConnection(c)
	})
	if err != nil {
		_ = c.send(SignalMessage{Type: "error", Error: err.Error()})
		h.closePeerConnection(c)
		return
	}
	h.completeOutboundAnswer(c, callID, answer.SDP)
}

func (h *Hub) completeOutboundAnswer(c *clientConn, callID, sdp string) {
	c.mu.Lock()
	c.callID = callID
	c.mu.Unlock()

	_ = c.send(SignalMessage{
		Type:   "answer",
		CallID: callID,
		SDP:    sdp,
	})

	c.mu.Lock()
	c.answerSent = true
	sendConnected := c.pendingConnectedID == callID && !c.connectedSent
	if sendConnected {
		c.connectedSent = true
		c.pendingConnectedID = ""
	}
	c.mu.Unlock()

	if sendConnected {
		h.sendConnectedMessages(c, callID)
	}
}

// OfferIncomingCall rings a connected WebRTC softphone and waits for answer/reject/cancel.
func (h *Hub) OfferIncomingCall(ctx context.Context, ext, callID, from string, relay *media.RelaySession) error {
	h.mu.RLock()
	c, ok := h.clients[ext]
	h.mu.RUnlock()
	if !ok {
		return fmt.Errorf("webrtc extension %s not connected", ext)
	}

	pc, err := h.newPeerConnection(c, relay, false)
	if err != nil {
		return err
	}

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		h.closePeerConnection(c)
		return err
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		h.closePeerConnection(c)
		return err
	}

	ansCh := make(chan string, 1)
	rejCh := make(chan struct{}, 1)
	c.mu.Lock()
	c.callID = callID
	c.pendingAnswer = ansCh
	c.pendingReject = rejCh
	c.mu.Unlock()

	if err := c.send(SignalMessage{
		Type:   "incoming_call",
		CallID: callID,
		From:   from,
		SDP:    offer.SDP,
	}); err != nil {
		h.closePeerConnection(c)
		return err
	}

	select {
	case answerSDP := <-ansCh:
		if err := pc.SetRemoteDescription(webrtc.SessionDescription{
			Type: webrtc.SDPTypeAnswer,
			SDP:  answerSDP,
		}); err != nil {
			h.closePeerConnection(c)
			return err
		}
		h.flushPendingICE(c, pc)
		if h.router != nil {
			enabled, active, locked := h.router.GetCallRecordingState(callID)
			_ = c.send(SignalMessage{
				Type:             "recording_state",
				CallID:           callID,
				RecordingEnabled: enabled,
				RecordingActive:  active,
				RecordingLocked:  locked,
			})
		}
		return nil
	case <-rejCh:
		h.closePeerConnection(c)
		return fmt.Errorf("call rejected by webrtc user")
	case <-ctx.Done():
		_ = c.send(SignalMessage{Type: "hangup", CallID: callID})
		h.closePeerConnection(c)
		return ctx.Err()
	case <-time.After(45 * time.Second):
		_ = c.send(SignalMessage{Type: "hangup", CallID: callID})
		h.closePeerConnection(c)
		return fmt.Errorf("webrtc ring timeout")
	}
}

// NotifyConnected tells the outbound WebRTC client that the remote leg answered.
func (h *Hub) NotifyConnected(ext, callID string) {
	h.mu.RLock()
	c, ok := h.clients[ext]
	h.mu.RUnlock()
	if !ok {
		return
	}
	c.mu.Lock()
	if c.callID == "" || !c.answerSent {
		if c.callID == "" || c.callID == callID {
			c.pendingConnectedID = callID
		}
		c.mu.Unlock()
		return
	}
	sendNow := c.callID == callID && !c.connectedSent
	if sendNow {
		c.connectedSent = true
	}
	c.mu.Unlock()
	if sendNow {
		h.sendConnectedMessages(c, callID)
	}
}

func (h *Hub) sendConnectedMessages(c *clientConn, callID string) {
	_ = c.send(SignalMessage{Type: "connected", CallID: callID})
	if h.router != nil {
		enabled, active, locked := h.router.GetCallRecordingState(callID)
		_ = c.send(SignalMessage{
			Type:             "recording_state",
			CallID:           callID,
			RecordingEnabled: enabled,
			RecordingActive:  active,
			RecordingLocked:  locked,
		})
	}
}

// NotifyHangup tells the WebRTC client that the remote leg disconnected.
func (h *Hub) NotifyHangup(ext, callID string) {
	h.mu.RLock()
	c, ok := h.clients[ext]
	h.mu.RUnlock()
	if !ok {
		return
	}
	c.mu.Lock()
	matches := c.callID == callID
	c.mu.Unlock()
	if matches {
		_ = c.send(SignalMessage{Type: "hangup", CallID: callID})
		h.closePeerConnection(c)
	}
}

func (h *Hub) closePeerConnection(c *clientConn) {
	c.mu.Lock()
	pc := c.pc
	relay := c.relay
	c.pc = nil
	c.relay = nil
	c.callID = ""
	c.isLegA = false
	c.answerSent = false
	c.connectedSent = false
	c.pendingConnectedID = ""
	c.dtmfSSRC = 0
	c.dtmfSeq = 0
	c.dtmfTS = 0
	c.pendingAnswer = nil
	c.pendingReject = nil
	c.remoteDescSet = false
	c.pendingICE = nil
	c.mu.Unlock()
	if pc != nil {
		_ = pc.Close()
	}
	if relay != nil {
		relay.Close()
	}
}

func (h *Hub) cleanupClient(c *clientConn) {
	c.mu.Lock()
	callID := c.callID
	ext := c.ext
	c.mu.Unlock()
	if callID != "" && h.router != nil {
		h.router.HangupCall(callID)
	}
	h.closePeerConnection(c)
	if ext != "" {
		h.mu.Lock()
		if cur, ok := h.clients[ext]; ok && cur == c {
			delete(h.clients, ext)
			if h.router != nil {
				h.router.RegisterWebRTC(ext, false)
			}
		}
		h.mu.Unlock()
		log.Printf("webrtc: extension %s disconnected", ext)
	}
}

// Ensure json import is used for future extensions.
var _ = json.Marshal

// HandleVoipTestWS runs an interactive WebSocket + WebRTC RTP echo diagnostic session
// so users can verify signaling, mic permissions, STUN/TURN ICE, and two-way audio.
func (h *Hub) HandleVoipTestWS(w http.ResponseWriter, r *http.Request) {
	ws, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()

	var wsMu sync.Mutex
	sendJSON := func(v any) {
		wsMu.Lock()
		defer wsMu.Unlock()
		_ = ws.WriteJSON(v)
	}

	var pc *webrtc.PeerConnection
	defer func() {
		if pc != nil {
			_ = pc.Close()
		}
	}()

	for {
		msgType, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		// Binary frames are used for upload throughput measurement.
		if msgType == 2 { // websocket.BinaryMessage
			continue
		}
		var msg SignalMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		switch msg.Type {
		case "ping":
			sendJSON(SignalMessage{Type: "pong"})
		case "speedtest_down":
			// Send 1 MB of binary payload in 64 KB chunks for download speed measurement.
			chunk := make([]byte, 64*1024)
			wsMu.Lock()
			for i := 0; i < 16; i++ {
				_ = ws.WriteMessage(2, chunk)
			}
			_ = ws.WriteJSON(SignalMessage{Type: "speedtest_down_done"})
			wsMu.Unlock()
		case "speedtest_up_done":
			sendJSON(SignalMessage{Type: "speedtest_up_ack"})
		case "ice_candidate":
			if pc != nil && msg.Candidate != nil {
				_ = pc.AddICECandidate(*msg.Candidate)
			}
		case "echo_offer":
			if pc != nil {
				_ = pc.Close()
			}
			m := &webrtc.MediaEngine{}
			_ = m.RegisterCodec(webrtc.RTPCodecParameters{
				RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000},
				PayloadType:        0,
			}, webrtc.RTPCodecTypeAudio)
			api := webrtc.NewAPI(webrtc.WithMediaEngine(m))
			cfg := webrtc.Configuration{}
			if len(h.iceURLs) > 0 {
				cfg.ICEServers = []webrtc.ICEServer{{
					URLs:           h.iceURLs,
					Username:       h.turnUser,
					Credential:     h.turnPass,
					CredentialType: webrtc.ICECredentialTypePassword,
				}}
			}
			var pcErr error
			pc, pcErr = api.NewPeerConnection(cfg)
			if pcErr != nil {
				sendJSON(SignalMessage{Type: "error", Error: pcErr.Error()})
				continue
			}
			echoTrack, _ := webrtc.NewTrackLocalStaticRTP(
				webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000},
				"audio", "sideband-echo",
			)
			_, _ = pc.AddTrack(echoTrack)
			pc.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
				buf := make([]byte, 1500)
				for {
					n, _, readErr := remote.Read(buf)
					if readErr != nil {
						return
					}
					_, _ = echoTrack.Write(buf[:n])
				}
			})
			pc.OnICECandidate(func(c *webrtc.ICECandidate) {
				if c == nil {
					return
				}
				init := c.ToJSON()
				sendJSON(SignalMessage{Type: "ice_candidate", Candidate: &init})
			})
			if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: msg.SDP}); err != nil {
				sendJSON(SignalMessage{Type: "error", Error: err.Error()})
				continue
			}
			ans, err := pc.CreateAnswer(nil)
			if err != nil {
				sendJSON(SignalMessage{Type: "error", Error: err.Error()})
				continue
			}
			_ = pc.SetLocalDescription(ans)
			sendJSON(SignalMessage{Type: "echo_answer", SDP: ans.SDP})
		}
	}
}
