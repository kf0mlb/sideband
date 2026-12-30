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
	legAConn     *net.UDPConn
	legARTCPConn *net.UDPConn
	legAPort     int
	legARemote   *net.UDPAddr
	legAWebRTC   func([]byte) error
	legAKind     LegKind
	legATxSRTP   *srtp.Context
	legARxSRTP   *srtp.Context

	legBConn         *net.UDPConn
	legBRTCPConn     *net.UDPConn
	legBPort         int
	legBRemote       *net.UDPAddr
	legBWebRTC       func([]byte) error
	legBKind         LegKind
	legBTxSRTP       *srtp.Context
	legBRxSRTP       *srtp.Context
	legBExpectsSRTP  atomic.Bool

	legAPacketHook   func([]byte)
	legBPacketHook   func([]byte)
	loggedLegARx     atomic.Bool
	loggedLegBRx     atomic.Bool
	loggedSRTPErr    atomic.Bool
	isT38            atomic.Bool
	closed           atomic.Bool
}

// SetT38Mode enables or disables T.38 UDPTL pass-through (allows packets <12 bytes and skips SRTP).
func (s *RelaySession) SetT38Mode(v bool) {
	s.isT38.Store(v)
}

// NewRelaySession creates a new anchored RTP relay session.
func NewRelaySession(pool *PortPool) *RelaySession {
	return &RelaySession{pool: pool}
}

// OpenSIPLegA allocates an RTP UDP socket (and odd-port RTCP socket per RFC 3550 §11) for Leg A.
func (s *RelaySession) OpenSIPLegA(initialRemote *net.UDPAddr) (int, error) {
	port, conn, err := s.pool.Alloc()
	if err != nil {
		return 0, err
	}
	rtcpConn, _ := net.ListenUDP("udp4", &net.UDPAddr{Port: port + 1})
	s.mu.Lock()
	s.legAKind = LegSIP
	s.legAPort = port
	s.legAConn = conn
	s.legARTCPConn = rtcpConn
	s.legARemote = initialRemote
	s.mu.Unlock()

	go s.readUDPLoop(conn, true)
	if rtcpConn != nil {
		go s.readRTCPLoop(rtcpConn, true)
	}
	return port, nil
}

// OpenSIPLegB allocates an RTP UDP socket (and odd-port RTCP socket per RFC 3550 §11) for Leg B.
func (s *RelaySession) OpenSIPLegB(initialRemote *net.UDPAddr) (int, error) {
	port, conn, err := s.pool.Alloc()
	if err != nil {
		return 0, err
	}
	rtcpConn, _ := net.ListenUDP("udp4", &net.UDPAddr{Port: port + 1})
	s.mu.Lock()
	s.legBKind = LegSIP
	s.legBPort = port
	s.legBConn = conn
	s.legBRTCPConn = rtcpConn
	s.legBRemote = initialRemote
	s.mu.Unlock()

	go s.readUDPLoop(conn, false)
	if rtcpConn != nil {
		go s.readRTCPLoop(rtcpConn, false)
	}
	return port, nil
}

// LegAPort returns the allocated local RTP port for Leg A.
func (s *RelaySession) LegAPort() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.legAPort
}

// LegBPort returns the allocated local RTP port for Leg B.
func (s *RelaySession) LegBPort() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.legBPort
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
		minLen := 12
		if s.isT38.Load() {
			minLen = 2
		}
		if n < minLen {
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
		if rxSRTP != nil && !s.isT38.Load() {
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
		if txSRTP != nil && !s.isT38.Load() {
			if cipher, encErr := txSRTP.EncryptRTP(nil, pkt, nil); encErr == nil {
				out = cipher
			}
		}
		_, _ = conn.WriteToUDP(out, remote)
	}
}

func (s *RelaySession) readRTCPLoop(conn *net.UDPConn, isLegA bool) {
	buf := make([]byte, 2048)
	for {
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if s.closed.Load() {
			return
		}
		pkt := make([]byte, n)
		copy(pkt, buf[:n])

		s.mu.RLock()
		var rxSRTP, txSRTP *srtp.Context
		var dstConn *net.UDPConn
		var dstRemote *net.UDPAddr
		if isLegA {
			rxSRTP = s.legARxSRTP
			txSRTP = s.legBTxSRTP
			dstConn = s.legBRTCPConn
			if s.legBRemote != nil {
				dstRemote = &net.UDPAddr{IP: s.legBRemote.IP, Port: s.legBRemote.Port + 1}
			}
		} else {
			rxSRTP = s.legBRxSRTP
			txSRTP = s.legATxSRTP
			dstConn = s.legARTCPConn
			if s.legARemote != nil {
				dstRemote = &net.UDPAddr{IP: s.legARemote.IP, Port: s.legARemote.Port + 1}
			}
		}
		s.mu.RUnlock()

		if rxSRTP != nil && !s.isT38.Load() {
			if plain, decErr := rxSRTP.DecryptRTCP(nil, pkt, nil); decErr == nil {
				pkt = plain
			} else {
				continue
			}
		}
		if dstConn != nil && dstRemote != nil {
			out := pkt
			if txSRTP != nil {
				if cipher, encErr := txSRTP.EncryptRTCP(nil, pkt, nil); encErr == nil {
					out = cipher
				}
			}
			_, _ = dstConn.WriteToUDP(out, dstRemote)
		}
	}
}

// Close tears down both RTP/RTCP sockets and releases their ports.
func (s *RelaySession) Close() {
	if !s.closed.CompareAndSwap(false, true) {
		return
	}
	s.mu.Lock()
	if s.legAConn != nil {
		_ = s.legAConn.Close()
		s.pool.Release(s.legAPort)
	}
	if s.legARTCPConn != nil {
		_ = s.legARTCPConn.Close()
	}
	if s.legBConn != nil {
		_ = s.legBConn.Close()
		s.pool.Release(s.legBPort)
	}
	if s.legBRTCPConn != nil {
		_ = s.legBRTCPConn.Close()
	}
	s.mu.Unlock()
}

// SDPMediaOffer represents parsed audio or T.38 image media details from an SDP offer (RFC 4566 / 3264 / 3362).
type SDPMediaOffer struct {
	IP            string
	Port          int
	Proto         string
	Payloads      []string
	RTPMap        map[string]string
	Direction     string // "sendrecv", "sendonly", "recvonly", "inactive"
	DTMFPT        int    // negotiated telephone-event PT (0 if not offered)
	IsT38         bool
	T38Attributes []string
}

// ParseSDPAudio extracts the connection IP and audio port from an SDP payload.
func ParseSDPAudio(sdp []byte) (ip string, port int, err error) {
	offer, err := ParseSDPAudioOffer(sdp)
	if err != nil {
		return "", 0, err
	}
	return offer.IP, offer.Port, nil
}

// ParseSDPAudioOffer parses the first audio m= line, connection address (media-level
// overriding session-level per RFC 4566), rtpmap, direction, and telephone-event PT.
func ParseSDPAudioOffer(sdp []byte) (SDPMediaOffer, error) {
	offer := SDPMediaOffer{
		RTPMap:    make(map[string]string),
		Direction: "sendrecv",
	}
	sessionIP := ""
	mediaIP := ""
	inAudio := false
	seenMedia := false

	for _, raw := range strings.Split(string(sdp), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "m=") {
			isAudio := strings.HasPrefix(line, "m=audio ")
			isT38 := strings.HasPrefix(line, "m=image ") && strings.Contains(strings.ToLower(line), "udptl") && strings.Contains(strings.ToLower(line), "t38")
			if (isAudio || isT38) && !seenMedia {
				inAudio = true
				seenMedia = true
				offer.IsT38 = isT38
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					if p, convErr := strconv.Atoi(fields[1]); convErr == nil {
						offer.Port = p
					}
				}
				if len(fields) >= 3 {
					offer.Proto = fields[2]
				}
				if len(fields) >= 4 {
					offer.Payloads = append(offer.Payloads, fields[3:]...)
				}
			} else {
				inAudio = false
			}
			continue
		}
		if strings.HasPrefix(line, "c=IN IP4 ") || strings.HasPrefix(line, "c=IN IP6 ") {
			addr := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(line, "c=IN IP4 "), "c=IN IP6 "))
			if idx := strings.IndexByte(addr, '/'); idx >= 0 {
				addr = addr[:idx]
			}
			if inAudio {
				mediaIP = addr
			} else if !seenMedia {
				sessionIP = addr
			}
			continue
		}
		if !inAudio {
			continue
		}
		switch {
		case strings.HasPrefix(line, "a=rtpmap:"):
			rest := strings.TrimPrefix(line, "a=rtpmap:")
			parts := strings.SplitN(rest, " ", 2)
			if len(parts) == 2 {
				pt := strings.TrimSpace(parts[0])
				enc := strings.TrimSpace(parts[1])
				offer.RTPMap[pt] = enc
				if strings.HasPrefix(strings.ToLower(enc), "telephone-event/") {
					if n, err := strconv.Atoi(pt); err == nil {
						offer.DTMFPT = n
					}
				}
			}
		case line == "a=sendonly" || line == "a=recvonly" || line == "a=inactive" || line == "a=sendrecv":
			offer.Direction = strings.TrimPrefix(line, "a=")
		case offer.IsT38 && strings.HasPrefix(strings.ToLower(line), "a=t38"):
			offer.T38Attributes = append(offer.T38Attributes, line)
		}
	}

	offer.IP = mediaIP
	if offer.IP == "" {
		offer.IP = sessionIP
	}
	if offer.IP == "" || offer.Port <= 0 {
		return offer, fmt.Errorf("invalid audio SDP: ip=%q port=%d", offer.IP, offer.Port)
	}
	return offer, nil
}

// BuildSDPAudio generates a clean G.711 (PCMU/PCMA) + RFC 4733 DTMF SDP body.
func BuildSDPAudio(advertiseIP string, rtpPort int, sessionID int64) []byte {
	return BuildSDPAudioWithCodecs(advertiseIP, rtpPort, sessionID, []string{"PCMU", "PCMA"})
}

// BuildSDPAudioWithCodecs generates an SDP body with the specified codec preference order.
func BuildSDPAudioWithCodecs(advertiseIP string, rtpPort int, sessionID int64, codecs []string) []byte {
	return BuildSDPAudioAnswer(advertiseIP, rtpPort, sessionID, codecs, nil)
}

// BuildSDPAudioAnswer generates an RFC 3264 §6.1 SDP answer (or RFC 3362 T.38 UDPTL answer)
// matching the offer's codecs, telephone-event payload type, and direction attribute.
func BuildSDPAudioAnswer(advertiseIP string, rtpPort int, sessionID int64, codecs []string, offer *SDPMediaOffer) []byte {
	if offer != nil && offer.IsT38 {
		return BuildSDPT38Answer(advertiseIP, rtpPort, sessionID, offer)
	}
	if len(codecs) == 0 {
		codecs = []string{"PCMU", "PCMA"}
	}
	allowed := make(map[string]bool)
	for _, raw := range codecs {
		allowed[strings.ToUpper(strings.TrimSpace(raw))] = true
	}

	var pts []string
	var rtpmaps strings.Builder
	seen := make(map[string]bool)

	addCodec := func(c string) {
		if seen[c] {
			return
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
		case "OPUS":
			if OpusAvailable() {
				pts = append(pts, "111")
				rtpmaps.WriteString("a=rtpmap:111 opus/48000/2\r\na=fmtp:111 minptime=10;useinbandfec=1\r\n")
			}
		}
	}

	if offer != nil && len(offer.Payloads) > 0 {
		// Intersect in offerer's preference order per RFC 3264 §6.1.
		for _, pt := range offer.Payloads {
			codecName := ""
			if enc, ok := offer.RTPMap[pt]; ok {
				codecName = strings.ToUpper(strings.SplitN(enc, "/", 2)[0])
			} else {
				switch pt {
				case "0":
					codecName = "PCMU"
				case "8":
					codecName = "PCMA"
				case "9":
					codecName = "G722"
				}
			}
			if codecName != "" && allowed[codecName] {
				addCodec(codecName)
			}
		}
	} else {
		for _, raw := range codecs {
			addCodec(strings.ToUpper(strings.TrimSpace(raw)))
		}
	}

	if len(pts) == 0 {
		addCodec("PCMU")
		addCodec("PCMA")
	}

	dtmfPT := "101"
	includeDTMF := true
	if offer != nil {
		if offer.DTMFPT > 0 {
			dtmfPT = strconv.Itoa(offer.DTMFPT)
		} else if len(offer.RTPMap) > 0 {
			includeDTMF = false
		}
	}
	if includeDTMF {
		pts = append(pts, dtmfPT)
		rtpmaps.WriteString(fmt.Sprintf("a=rtpmap:%s telephone-event/8000\r\na=fmtp:%s 0-16\r\n", dtmfPT, dtmfPT))
	}

	dir := "sendrecv"
	if offer != nil {
		switch offer.Direction {
		case "sendonly":
			dir = "recvonly"
		case "recvonly":
			dir = "sendonly"
		case "inactive":
			dir = "inactive"
		}
	}

	sdp := fmt.Sprintf(
		"v=0\r\n"+
			"o=sideband %d %d IN IP4 %s\r\n"+
			"s=Sideband PBX\r\n"+
			"c=IN IP4 %s\r\n"+
			"t=0 0\r\n"+
			"m=audio %d RTP/AVP %s\r\n"+
			"%s"+
			"a=ptime:20\r\n"+
			"a=%s\r\n",
		sessionID, sessionID, advertiseIP, advertiseIP, rtpPort, strings.Join(pts, " "), rtpmaps.String(), dir,
	)
	return []byte(sdp)
}

// BuildSDPT38Answer generates an RFC 3362 / ITU-T T.38 UDPTL SDP answer.
func BuildSDPT38Answer(advertiseIP string, udptlPort int, sessionID int64, offer *SDPMediaOffer) []byte {
	var attrs strings.Builder
	if offer != nil && len(offer.T38Attributes) > 0 {
		for _, a := range offer.T38Attributes {
			attrs.WriteString(a)
			attrs.WriteString("\r\n")
		}
	} else {
		attrs.WriteString("a=T38FaxVersion:0\r\n")
		attrs.WriteString("a=T38MaxBitRate:14400\r\n")
		attrs.WriteString("a=T38FaxRateManagement:transferredTCF\r\n")
		attrs.WriteString("a=T38FaxMaxBuffer:262\r\n")
		attrs.WriteString("a=T38FaxMaxDatagram:176\r\n")
		attrs.WriteString("a=T38FaxUdpEC:t38UDPRedundancy\r\n")
	}
	sdp := fmt.Sprintf(
		"v=0\r\n"+
			"o=sideband %d %d IN IP4 %s\r\n"+
			"s=Sideband PBX\r\n"+
			"c=IN IP4 %s\r\n"+
			"t=0 0\r\n"+
			"m=image %d udptl t38\r\n"+
			"%s",
		sessionID, sessionID, advertiseIP, advertiseIP, udptlPort, attrs.String(),
	)
	return []byte(sdp)
}
