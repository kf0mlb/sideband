package media

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/srtp/v3"
)

// PortPool allocates even RTP ports from a configured range.
type PortPool struct {
	mu   sync.Mutex
	min  int
	max  int
	next int
	used map[int]bool
}

// NewPortPool creates an RTP port allocator for [minPort, maxPort].
func NewPortPool(minPort, maxPort int) *PortPool {
	if minPort%2 != 0 {
		minPort++
	}
	if maxPort <= minPort {
		maxPort = minPort + 1000
	}
	return &PortPool{
		min:  minPort,
		max:  maxPort,
		next: minPort,
		used: make(map[int]bool),
	}
}

// Alloc reserves an even UDP port and binds it on all interfaces.
func (p *PortPool) Alloc() (int, *net.UDPConn, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	total := (p.max - p.min) / 2
	for i := 0; i <= total; i++ {
		port := p.next
		p.next += 2
		if p.next > p.max {
			p.next = p.min
		}
		if p.used[port] {
			continue
		}
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
		if err != nil {
			continue
		}
		p.used[port] = true
		return port, conn, nil
	}
	return 0, nil, fmt.Errorf("no free RTP ports in range %d-%d", p.min, p.max)
}

// Release frees a previously allocated port.
func (p *PortPool) Release(port int) {
	p.mu.Lock()
	delete(p.used, port)
	p.mu.Unlock()
}

// LegKind identifies whether a media leg is a UDP SIP socket or an in-process WebRTC track.
type LegKind int

const (
	LegSIP LegKind = iota
	LegWebRTC
)

// RelaySession anchors and bridges RTP media between Leg A and Leg B.
type RelaySession struct {
	pool *PortPool

	mu          sync.RWMutex
	legAConn    *net.UDPConn
	legAPort    int
	legARemote  *net.UDPAddr
	legAWebRTC  func([]byte) error
	legAKind    LegKind
	legATxSRTP  *srtp.Context
	legARxSRTP  *srtp.Context

	legBConn    *net.UDPConn
	legBPort    int
	legBRemote  *net.UDPAddr
	legBWebRTC  func([]byte) error
	legBKind    LegKind
	legBTxSRTP       *srtp.Context
	legBRxSRTP       *srtp.Context
	legBExpectsSRTP  atomic.Bool

	legAPacketHook   func([]byte)
	legBPacketHook   func([]byte)
	loggedLegARx     atomic.Bool
	loggedLegBRx     atomic.Bool
	loggedSRTPErr  atomic.Bool
	closed         atomic.Bool
}

// NewRelaySession creates a new anchored RTP relay session.
func NewRelaySession(pool *PortPool) *RelaySession {
	return &RelaySession{pool: pool}
}

// OpenSIPLegA allocates an RTP UDP socket for Leg A and starts reading packets.
func (s *RelaySession) OpenSIPLegA(initialRemote *net.UDPAddr) (int, error) {
	port, conn, err := s.pool.Alloc()
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	s.legAKind = LegSIP
	s.legAPort = port
	s.legAConn = conn
	s.legARemote = initialRemote
	s.mu.Unlock()

	go s.readUDPLoop(conn, true)
	return port, nil
}

// OpenSIPLegB allocates an RTP UDP socket for Leg B and starts reading packets.
func (s *RelaySession) OpenSIPLegB(initialRemote *net.UDPAddr) (int, error) {
	port, conn, err := s.pool.Alloc()
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	s.legBKind = LegSIP
	s.legBPort = port
	s.legBConn = conn
	s.legBRemote = initialRemote
	s.mu.Unlock()

	go s.readUDPLoop(conn, false)
	return port, nil
}

// SetLegARemote updates Leg A's destination RTP address (from SDP answer/offer).
func (s *RelaySession) SetLegARemote(addr *net.UDPAddr) {
	s.mu.Lock()
	s.legARemote = addr
	s.mu.Unlock()
}

// SetLegBRemote updates Leg B's destination RTP address.
func (s *RelaySession) SetLegBRemote(addr *net.UDPAddr) {
	s.mu.Lock()
	s.legBRemote = addr
	s.mu.Unlock()
}

// SetLegASRTP configures SDES-SRTP encrypt (tx) and decrypt (rx) contexts on Leg A.
func (s *RelaySession) SetLegASRTP(tx, rx *srtp.Context) {
	s.mu.Lock()
	s.legATxSRTP = tx
	s.legARxSRTP = rx
	s.mu.Unlock()
}

// SetLegBExpectsSRTP marks Leg B as SRTP-only so early-media encrypted packets aren't forwarded before keys arrive.
func (s *RelaySession) SetLegBExpectsSRTP(v bool) {
	s.legBExpectsSRTP.Store(v)
}

// SetLegBSRTP configures SDES-SRTP encrypt (tx) and decrypt (rx) contexts on Leg B.
func (s *RelaySession) SetLegBSRTP(tx, rx *srtp.Context) {
	s.mu.Lock()
	s.legBTxSRTP = tx
	s.legBRxSRTP = rx
	s.mu.Unlock()
}

// AttachWebRTCLegA attaches a WebRTC audio writer as Leg A.
func (s *RelaySession) AttachWebRTCLegA(writeFn func([]byte) error) {
	s.mu.Lock()
	s.legAKind = LegWebRTC
	s.legAWebRTC = writeFn
	s.mu.Unlock()
}

// AttachWebRTCLegB attaches a WebRTC audio writer as Leg B.
func (s *RelaySession) AttachWebRTCLegB(writeFn func([]byte) error) {
	s.mu.Lock()
	s.legBKind = LegWebRTC
	s.legBWebRTC = writeFn
	s.mu.Unlock()
}

// SetLegAPacketHook registers an optional tap on incoming RTP packets from Leg A.
func (s *RelaySession) SetLegAPacketHook(fn func([]byte)) {
	s.mu.Lock()
	s.legAPacketHook = fn
	s.mu.Unlock()
}

// SetLegBPacketHook registers an optional tap on incoming RTP packets from Leg B.
func (s *RelaySession) SetLegBPacketHook(fn func([]byte)) {
	s.mu.Lock()
	s.legBPacketHook = fn
	s.mu.Unlock()
}

// SendToLegA injects an RTP packet toward Leg A.
func (s *RelaySession) SendToLegA(pkt []byte) {
	if !s.closed.Load() {
		s.forward(true, pkt)
	}
}

// SendToLegB injects an RTP packet toward Leg B.
func (s *RelaySession) SendToLegB(pkt []byte) {
	if !s.closed.Load() {
		s.forward(false, pkt)
	}
}

// PushFromWebRTC forwards an incoming raw RTP packet from a WebRTC leg to the peer leg.
func (s *RelaySession) PushFromWebRTC(fromA bool, pkt []byte) {
	if s.closed.Load() {
		return
	}
	if fromA {
		s.mu.RLock()
		hook := s.legAPacketHook
		s.mu.RUnlock()
		if hook != nil {
			hook(pkt)
		}
	}
	s.forward(!fromA, pkt)
}

func (s *RelaySession) readUDPLoop(conn *net.UDPConn, isLegA bool) {
	buf := make([]byte, 2048)
	for !s.closed.Load() {
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		if n < 12 {
			continue
		}
		// Symmetric RTP: learn actual NATed source address from incoming media.
		s.mu.Lock()
		if isLegA {
			s.legARemote = src
		} else {
			s.legBRemote = src
		}
		hook := s.legAPacketHook
		if !isLegA {
			hook = s.legBPacketHook
		}
		rxSRTP := s.legBRxSRTP
		if isLegA {
			rxSRTP = s.legARxSRTP
		}
		s.mu.Unlock()

		pkt := buf[:n]
		if !isLegA && s.legBExpectsSRTP.Load() && rxSRTP == nil {
			continue
		}
		if isLegA && s.loggedLegARx.CompareAndSwap(false, true) {
			fmt.Printf("media: first LegA UDP packet (%d bytes) from %s (srtp=%v)\n", n, src.String(), rxSRTP != nil)
		}
		if !isLegA && s.loggedLegBRx.CompareAndSwap(false, true) {
			fmt.Printf("media: first LegB UDP packet (%d bytes) from %s (srtp=%v)\n", n, src.String(), rxSRTP != nil)
		}
		if rxSRTP != nil {
			plain, decErr := rxSRTP.DecryptRTP(nil, pkt, nil)
			if decErr != nil {
				if s.loggedSRTPErr.CompareAndSwap(false, true) {
					fmt.Printf("media: SRTP decrypt error (legA=%v): %v\n", isLegA, decErr)
				}
				continue
			}
			pkt = plain
		}
		if hook != nil {
			hook(pkt)
		}
		s.forward(!isLegA, pkt)
	}
}

func (s *RelaySession) forward(toLegA bool, pkt []byte) {
	s.mu.RLock()
	var (
		kind     LegKind
		conn     *net.UDPConn
		remote   *net.UDPAddr
		webrtcFn func([]byte) error
		txSRTP   *srtp.Context
	)
	if toLegA {
		kind = s.legAKind
		conn = s.legAConn
		remote = s.legARemote
		webrtcFn = s.legAWebRTC
		txSRTP = s.legATxSRTP
	} else {
		kind = s.legBKind
		conn = s.legBConn
		remote = s.legBRemote
		webrtcFn = s.legBWebRTC
		txSRTP = s.legBTxSRTP
	}
	s.mu.RUnlock()

	if kind == LegWebRTC {
		if webrtcFn != nil {
			_ = webrtcFn(pkt)
		}
		return
	}
	if conn != nil && remote != nil {
		out := pkt
		if txSRTP != nil {
			if cipher, encErr := txSRTP.EncryptRTP(nil, pkt, nil); encErr == nil {
				out = cipher
			}
		}
		_, _ = conn.WriteToUDP(out, remote)
	}
}

// Close tears down both RTP sockets and releases their ports.
func (s *RelaySession) Close() {
	if !s.closed.CompareAndSwap(false, true) {
		return
	}
	s.mu.Lock()
	if s.legAConn != nil {
		_ = s.legAConn.Close()
		s.pool.Release(s.legAPort)
	}
	if s.legBConn != nil {
		_ = s.legBConn.Close()
		s.pool.Release(s.legBPort)
	}
	s.mu.Unlock()
}

// ParseSDPAudio extracts the connection IP and audio port from an SDP payload.
func ParseSDPAudio(sdp []byte) (ip string, port int, err error) {
	lines := strings.Split(string(sdp), "\n")
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "c=IN IP4 ") {
			ip = strings.TrimSpace(strings.TrimPrefix(line, "c=IN IP4 "))
		} else if strings.HasPrefix(line, "m=audio ") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				p, convErr := strconv.Atoi(fields[1])
				if convErr == nil {
					port = p
				}
			}
		}
	}
	if ip == "" || port <= 0 {
		return "", 0, fmt.Errorf("invalid audio SDP: ip=%q port=%d", ip, port)
	}
	return ip, port, nil
}

// BuildSDPAudio generates a clean G.711 (PCMU/PCMA) + RFC 2833 DTMF SDP body.
func BuildSDPAudio(advertiseIP string, rtpPort int, sessionID int64) []byte {
	return BuildSDPAudioWithCodecs(advertiseIP, rtpPort, sessionID, []string{"PCMU", "PCMA"})
}

// BuildSDPAudioWithCodecs generates an SDP body with the specified codec preference order.
func BuildSDPAudioWithCodecs(advertiseIP string, rtpPort int, sessionID int64, codecs []string) []byte {
	if len(codecs) == 0 {
		codecs = []string{"PCMU", "PCMA"}
	}
	var pts []string
	var rtpmaps strings.Builder
	seen := make(map[string]bool)
	for _, raw := range codecs {
		c := strings.ToUpper(strings.TrimSpace(raw))
		if seen[c] {
			continue
		}
		seen[c] = true
		switch c {
		case "PCMU":
			pts = append(pts, "0")
			rtpmaps.WriteString("a=rtpmap:0 PCMU/8000\r\n")
		case "PCMA":
			pts = append(pts, "8")
			rtpmaps.WriteString("a=rtpmap:8 PCMA/8000\r\n")
		case "G722":
			pts = append(pts, "9")
			rtpmaps.WriteString("a=rtpmap:9 G722/8000\r\n")
		}
	}
	if len(pts) == 0 {
		pts = []string{"0", "8"}
		rtpmaps.WriteString("a=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000\r\n")
	}
	pts = append(pts, "101")

	sdp := fmt.Sprintf(
		"v=0\r\n"+
			"o=sideband %d %d IN IP4 %s\r\n"+
			"s=Sideband PBX\r\n"+
			"c=IN IP4 %s\r\n"+
			"t=0 0\r\n"+
			"m=audio %d RTP/AVP %s\r\n"+
			"%s"+
			"a=rtpmap:101 telephone-event/8000\r\n"+
			"a=fmtp:101 0-16\r\n"+
			"a=ptime:20\r\n"+
			"a=sendrecv\r\n",
		sessionID, sessionID, advertiseIP, advertiseIP, rtpPort, strings.Join(pts, " "), rtpmaps.String(),
	)
	return []byte(sdp)
}
