package web

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"sideband/internal/config"
	"sideband/internal/store"
)

func TestWebPasswordHashAndAuthProtection(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open failed: %v", err)
	}
	defer st.Close()

	ext, err := st.GetExtensionByNumber("1001")
	if err != nil {
		t.Fatalf("GetExtensionByNumber failed: %v", err)
	}
	// Legacy SIPSecret fallback works initially.
	if !verifyExtensionPassword(ext, "secret1001") {
		t.Fatalf("expected legacy SIPSecret fallback to verify")
	}
	// Setting bcrypt WebPasswordHash overrides SIPSecret for web login.
	hash, err := hashWebPassword("MyStr0ngWebPass!")
	if err != nil {
		t.Fatalf("hashWebPassword failed: %v", err)
	}
	if err := st.SetExtensionWebPassword("1001", hash); err != nil {
		t.Fatalf("SetExtensionWebPassword failed: %v", err)
	}
	ext, _ = st.GetExtensionByNumber("1001")
	if verifyExtensionPassword(ext, "secret1001") {
		t.Fatalf("expected SIPSecret to be rejected once WebPasswordHash is set")
	}
	if !verifyExtensionPassword(ext, "MyStr0ngWebPass!") {
		t.Fatalf("expected bcrypt WebPasswordHash to verify")
	}

	// Verify previously unauthenticated routes now redirect/block unauthenticated requests.
	srv, err := NewServer("", config.Default(), st, nil, nil)
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	h := srv.Handler()
	for _, route := range []string{"/api/status", "/api/parked", "/api/phonebook", "/phones/create", "/templates/phone/create"} {
		req := httptest.NewRequest(http.MethodGet, route, nil)
		req.RemoteAddr = "127.0.0.1:12345"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther && rec.Code != http.StatusForbidden {
			t.Fatalf("expected unauthenticated %s to redirect or forbid, got %d", route, rec.Code)
		}
	}
}

func TestLoginRateLimiterAndHTTPSCookie(t *testing.T) {
	lim := newLoginRateLimiter(3, time.Minute)
	if lim.isBlocked("192.0.2.1") {
		t.Fatalf("unexpected initial block")
	}
	lim.recordFailure("192.0.2.1")
	lim.recordFailure("192.0.2.1")
	lim.recordFailure("192.0.2.1")
	if !lim.isBlocked("192.0.2.1") {
		t.Fatalf("expected IP to be blocked after 3 failures")
	}
	lim.clear("192.0.2.1")
	if lim.isBlocked("192.0.2.1") {
		t.Fatalf("expected block to clear after clear()")
	}

	reqHTTP := httptest.NewRequest(http.MethodGet, "http://localhost:8080/", nil)
	if isHTTPSRequest(reqHTTP) {
		t.Fatalf("expected plain HTTP request not to be treated as HTTPS")
	}
	reqTLS := httptest.NewRequest(http.MethodGet, "https://pbx.example.com/", nil)
	reqTLS.TLS = &tls.ConnectionState{}
	if !isHTTPSRequest(reqTLS) {
		t.Fatalf("expected TLS request to be treated as HTTPS")
	}
}
