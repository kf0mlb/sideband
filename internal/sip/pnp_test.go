package sip

import (
	"net"
	"strings"
	"testing"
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
