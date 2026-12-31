package webrtc

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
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
