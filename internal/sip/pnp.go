package sip

import (
	"context"
	"fmt"
	"log"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"
)

const pnpMulticastAddr = "224.0.1.75:5060"

// listenPnPMulticast joins the standard SIP Plug-and-Play multicast group (224.0.1.75:5060)
// on active LAN IPv4 interfaces so newly booted Fanvil/Yealink/Poly/Snom phones auto-discover /prov/.
func (s *Server) listenPnPMulticast(ctx context.Context) {
	maddr, err := net.ResolveUDPAddr("udp4", pnpMulticastAddr)
	if err != nil {
		log.Printf("sip: pnp multicast resolve failed: %v", err)
		return
	}

	var conns []*net.UDPConn
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagMulticast == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		if !ifaceHasRoutableIPv4(ifc) {
			continue
		}
		ifaceCopy := ifc
		c, err := net.ListenMulticastUDP("udp4", &ifaceCopy, maddr)
		if err != nil {
			continue
		}
		_ = c.SetReadBuffer(64 * 1024)
		conns = append(conns, c)
	}
	if len(conns) == 0 {
		if c, err := net.ListenMulticastUDP("udp4", nil, maddr); err == nil {
			_ = c.SetReadBuffer(64 * 1024)
			conns = append(conns, c)
		} else {
			log.Printf("sip: pnp multicast %s disabled (%v)", pnpMulticastAddr, err)
			return
		}
	}

	log.Printf("sip: pnp multicast listening on %s (%d interface(s))", pnpMulticastAddr, len(conns))

	go func() {
		<-ctx.Done()
		for _, c := range conns {
			_ = c.Close()
		}
	}()

	for _, c := range conns {
		conn := c
		go func() {
			buf := make([]byte, 4096)
			for {
				n, src, rErr := conn.ReadFromUDP(buf)
				if rErr != nil {
					return
				}
				if n == 0 || src == nil {
					continue
				}
				pkt := string(buf[:n])
				s.handleRawPnPPacket(pkt, src)
			}
		}()
	}
}

func ifaceHasRoutableIPv4(ifc net.Interface) bool {
	addrs, err := ifc.Addrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		ipNet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip4 := ipNet.IP.To4()
		if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
			continue
		}
		return true
	}
	return false
}

func (s *Server) handleRawPnPPacket(raw string, src *net.UDPAddr) {
	if !strings.HasPrefix(raw, "SUBSCRIBE ") {
		return
	}
	hdrs := parseRawSIPHeaders(raw)
	ev := hdrs["event"]
	if !strings.Contains(strings.ToLower(ev), "ua-profile") {
		return
	}

	// Open a unicast UDP socket toward the phone so the OS selects the exact matching LAN interface IP.
	replyConn, err := net.DialUDP("udp4", nil, src)
	if err != nil {
		log.Printf("sip: pnp dial %s failed: %v", src, err)
		return
	}
	defer replyConn.Close()

	localAddr := replyConn.LocalAddr().(*net.UDPAddr)
	provURL := s.pnpProvisioningURL(localAddr.IP.String())
	okResp, notifyReq := buildPnPResponses(hdrs, src, localAddr, provURL)

	_ = replyConn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, _ = replyConn.Write([]byte(okResp))
	_, _ = replyConn.Write([]byte(notifyReq))

	log.Printf("sip: pnp discovered phone from %s -> %s", src.String(), provURL)
	if s.store != nil {
		s.store.InsertEventLog("info", "pnp", fmt.Sprintf("SIP PnP discovery from %s (%s) -> %s", src.IP.String(), ev, provURL))
	}
}

func (s *Server) pnpProvisioningURL(localIP string) string {
	cfg := s.currentConfig()
	httpAddr := cfg.HTTPAddr
	if httpAddr == "" {
		httpAddr = ":8080"
	}
	_, portStr, _ := net.SplitHostPort(httpAddr)
	if portStr == "" {
		portStr = "8080"
	}
	scheme := "http"
	host := localIP
	if host == "" {
		host = s.advertiseIP()
	}
	if cfg.ACMEDomain != "" && !isPrivateIPStr(localIP) {
		scheme = "https"
		host = cfg.ACMEDomain
	}
	return fmt.Sprintf("%s://%s:%s/prov/", scheme, host, portStr)
}

func isPrivateIPStr(ipStr string) bool {
	ip := net.ParseIP(ipStr)
	return ip != nil && (ip.IsPrivate() || ip.IsLoopback())
}

func parseRawSIPHeaders(raw string) map[string]string {
	out := make(map[string]string)
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for i := 1; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			break
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(line[:colon]))
		v := strings.TrimSpace(line[colon+1:])
		if _, exists := out[k]; !exists {
			out[k] = v
		}
	}
	return out
}

func buildPnPResponses(hdrs map[string]string, src, local *net.UDPAddr, provURL string) (okResp, notifyReq string) {
	toTag := uuid.NewString()[:8]
	via := hdrs["via"]
	from := hdrs["from"]
	to := hdrs["to"]
	callID := hdrs["call-id"]
	cseq := hdrs["cseq"]
	if cseq == "" {
		cseq = "1 SUBSCRIBE"
	}
	toWithTag := to
	if !strings.Contains(strings.ToLower(toWithTag), ";tag=") {
		toWithTag += ";tag=" + toTag
	}

	okResp = strings.Join([]string{
		"SIP/2.0 200 OK",
		"Via: " + via,
		"From: " + from,
		"To: " + toWithTag,
		"Call-ID: " + callID,
		"CSeq: " + cseq,
		"Expires: 0",
		"Content-Length: 0",
		"",
		"",
	}, "\r\n")

	targetURI := fmt.Sprintf("sip:%s:%d", src.IP.String(), src.Port)
	if contact := hdrs["contact"]; contact != "" {
		if start := strings.IndexByte(contact, '<'); start >= 0 {
			if end := strings.IndexByte(contact[start+1:], '>'); end > 0 {
				targetURI = contact[start+1 : start+1+end]
			}
		}
	}
	branch := "z9hG4bK" + uuid.NewString()[:12]
	notifyReq = strings.Join([]string{
		fmt.Sprintf("NOTIFY %s SIP/2.0", targetURI),
		fmt.Sprintf("Via: SIP/2.0/UDP %s:%d;branch=%s;rport", local.IP.String(), local.Port, branch),
		"Max-Forwards: 70",
		"From: " + toWithTag,
		"To: " + from,
		"Call-ID: " + callID,
		"CSeq: 1 NOTIFY",
		"Event: ua-profile",
		"Subscription-State: terminated;reason=noresource",
		"Content-Type: application/url",
		fmt.Sprintf("Content-Length: %d", len(provURL)),
		"",
		provURL,
	}, "\r\n")
	return okResp, notifyReq
}
