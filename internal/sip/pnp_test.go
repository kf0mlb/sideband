package sip

import (
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestBuildPnPResponses(t *testing.T) {
	raw := strings.Join([]string{
		"SUBSCRIBE sip:MAC0c383e112233@224.0.1.75 SIP/2.0",
		"Via: SIP/2.0/UDP 192.168.1.50:5060;branch=z9hG4bK12345",
		"From: <sip:MAC0c383e112233@224.0.1.75>;tag=abc123",
		"To: <sip:MAC0c383e112233@224.0.1.75>",
		"Call-ID: pnp-test-call-id",
		"CSeq: 1 SUBSCRIBE",
		"Contact: <sip:192.168.1.50:5060>",
		"Event: ua-profile;profile-type=device;vendor=\"Fanvil\";model=\"X3U\";version=\"2.4.0\"",
		"Expires: 0",
		"Content-Length: 0",
		"",
		"",
	}, "\r\n")

	hdrs := parseRawSIPHeaders(raw)
	if !strings.Contains(hdrs["event"], "ua-profile") {
		t.Fatalf("expected ua-profile event, got %q", hdrs["event"])
	}

	src := &net.UDPAddr{IP: net.ParseIP("192.168.1.50"), Port: 5060}
	local := &net.UDPAddr{IP: net.ParseIP("192.168.1.10"), Port: 55000}
	provURL := "http://192.168.1.10:8080/prov/"

	okResp, notifyReq := buildPnPResponses(hdrs, src, local, provURL)
	if !strings.HasPrefix(okResp, "SIP/2.0 200 OK\r\n") || !strings.Contains(okResp, "Call-ID: pnp-test-call-id") || !strings.Contains(okResp, ";tag=") {
		t.Fatalf("unexpected 200 OK response:\n%s", okResp)
	}
	if !strings.HasPrefix(notifyReq, "NOTIFY sip:192.168.1.50:5060 SIP/2.0\r\n") ||
		!strings.Contains(notifyReq, "Content-Type: application/url") ||
		!strings.HasSuffix(notifyReq, "\r\n\r\n"+provURL) {
		t.Fatalf("unexpected NOTIFY request:\n%s", notifyReq)
	}
}

type mockPacket struct {
	data []byte
	addr net.Addr
}

type mockPacketConn struct {
	pkts []mockPacket
}

func (m *mockPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	if len(m.pkts) == 0 {
		return 0, nil, io.EOF
	}
	pkt := m.pkts[0]
	m.pkts = m.pkts[1:]
	n := copy(p, pkt.data)
	return n, pkt.addr, nil
}
func (m *mockPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) { return len(p), nil }
func (m *mockPacketConn) Close() error                                 { return nil }
func (m *mockPacketConn) LocalAddr() net.Addr                          { return &net.UDPAddr{IP: net.IPv4zero, Port: 5060} }
func (m *mockPacketConn) SetDeadline(time.Time) error                  { return nil }
func (m *mockPacketConn) SetReadDeadline(time.Time) error              { return nil }
func (m *mockPacketConn) SetWriteDeadline(time.Time) error             { return nil }

func TestPnPPacketConnRoutesSubscribeAndPassesRegister(t *testing.T) {
	src := &net.UDPAddr{IP: net.ParseIP("172.30.19.62"), Port: 5060}
	pnpSub := "SUBSCRIBE sip:MAC0c383e3b20df@224.0.1.75 SIP/2.0\r\nEvent: ua-profile;profile-type=\"device\"\r\n\r\n"
	regPkt := "REGISTER sip:172.30.19.19:5060 SIP/2.0\r\nFrom: <sip:1000@172.30.19.19:5060>\r\n\r\n"

	mock := &mockPacketConn{
		pkts: []mockPacket{
			{data: []byte(pnpSub), addr: src},
			{data: []byte(regPkt), addr: src},
		},
	}

	pnpCh := make(chan string, 1)
	conn := &pnpPacketConn{
		PacketConn: mock,
		onPnP: func(raw string, gotSrc *net.UDPAddr) {
			pnpCh <- raw
		},
	}

	buf := make([]byte, 4096)
	n, addr, err := conn.ReadFrom(buf)
	if err != nil {
		t.Fatalf("ReadFrom returned unexpected error: %v", err)
	}
	if string(buf[:n]) != regPkt {
		t.Fatalf("expected REGISTER packet to pass through, got %q", string(buf[:n]))
	}
	if addr.String() != src.String() {
		t.Fatalf("expected src %s, got %s", src, addr)
	}
	select {
	case gotPnP := <-pnpCh:
		if gotPnP != pnpSub {
			t.Fatalf("unexpected PnP packet: %q", gotPnP)
		}
	case <-time.After(time.Second):
		t.Fatalf("expected PnP SUBSCRIBE packet to be dispatched to onPnP")
	}
}
