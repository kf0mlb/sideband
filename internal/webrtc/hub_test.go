package webrtc

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sideband/internal/media"
)

func TestCheckWSOrigin(t *testing.T) {
	cases := []struct {
		name   string
		host   string
		origin string
		want   bool
	}{
		{"empty origin", "pbx.example.com:8080", "", true},
		{"exact match", "pbx.example.com:8080", "https://pbx.example.com:8080", true},
		{"localhost dev", "pbx.example.com:8080", "http://localhost:8080", true},
		{"127.0.0.1 dev", "pbx.example.com:8080", "http://127.0.0.1:8080", true},
		{"prefix bypass on host", "pbx.example.com", "https://pbx.example.com.evil.com", false},
		{"prefix bypass on localhost", "pbx.example.com", "http://localhost.evil.com", false},
		{"prefix bypass on 127.0.0.1", "pbx.example.com", "http://127.0.0.1.evil.com", false},
		{"different host", "pbx.example.com", "https://attacker.example", false},
		{"non-http scheme", "pbx.example.com", "javascript://pbx.example.com", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/ws/phone", nil)
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if got := checkWSOrigin(req); got != tc.want {
				t.Fatalf("checkWSOrigin(%q, host=%q) = %v, want %v", tc.origin, tc.host, got, tc.want)
			}
		})
	}
}

func TestWSAuthLimiter(t *testing.T) {
	lim := newWSAuthLimiter(3, time.Minute)
	if lim.isBlocked("192.0.2.9") {
		t.Fatalf("unexpected initial block")
	}
	lim.recordFailure("192.0.2.9")
	lim.recordFailure("192.0.2.9")
	if lim.isBlocked("192.0.2.9") {
		t.Fatalf("should not block before maxFails")
	}
	lim.recordFailure("192.0.2.9")
	if !lim.isBlocked("192.0.2.9") {
		t.Fatalf("expected block after 3 failures")
	}
	lim.clear("192.0.2.9")
	if lim.isBlocked("192.0.2.9") {
		t.Fatalf("expected clear() to remove block")
	}
}

func TestHandleMessageDTMFInjectsRFC4733(t *testing.T) {
	pool := media.NewPortPool(30000, 30020)
	relay := media.NewRelaySession(pool)
	defer relay.Close()

	var dedup media.DTMFDeduplicator
	var got []string
	relay.SetLegAPacketHook(func(pkt []byte) {
		if d, ok := dedup.Accept(pkt, 101); ok {
			got = append(got, d)
		}
	})

	h := NewHub(nil, pool, nil, "", "")
	c := &clientConn{
		ext:    "1001",
		callID: "call-vm-1",
		relay:  relay,
		isLegA: true,
	}

	for _, d := range []string{"1", "1", "2", "#"} {
		h.handleMessage(c, SignalMessage{Type: "dtmf", Digit: d})
	}

	want := "112#"
	if strings.Join(got, "") != want {
		t.Fatalf("expected DTMF digits %q, got %q", want, strings.Join(got, ""))
	}
}

func TestNotifyConnectedBeforeAnswerSent(t *testing.T) {
	h := NewHub(nil, nil, nil, "", "")
	var sent []SignalMessage
	c := &clientConn{
		ext: "1001",
		sendFn: func(msg SignalMessage) error {
			sent = append(sent, msg)
			return nil
		},
	}
	h.mu.Lock()
	h.clients["1001"] = c
	h.mu.Unlock()

	// Simulate answerLegAForPBXMedia calling NotifyConnected before
	// startOutboundWebRTCCall finishes assigning c.callID and sending answer.
	h.NotifyConnected("1001", "call-vm-1")
	h.completeOutboundAnswer(c, "call-vm-1", "v=0\r\n")
	// Subsequent NotifyConnected (e.g. when connectLegB returns) must not duplicate.
	h.NotifyConnected("1001", "call-vm-1")

	if len(sent) != 2 {
		t.Fatalf("expected 2 messages [answer, connected], got %d: %+v", len(sent), sent)
	}
	if sent[0].Type != "answer" || sent[1].Type != "connected" {
		t.Fatalf("expected [answer, connected], got [%s, %s]", sent[0].Type, sent[1].Type)
	}
}
