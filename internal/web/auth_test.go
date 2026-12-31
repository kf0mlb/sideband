package web

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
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

func TestSecurityRedactionIDORAndRoleEscalation(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open failed: %v", err)
	}
	defer st.Close()

	srv, err := NewServer("", config.Default(), st, nil, nil)
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	h := srv.Handler()

	cookieFor := func(extNum string) *http.Cookie {
		return &http.Cookie{
			Name:  sessionCookieName,
			Value: srv.signSession(extNum, time.Now().Add(time.Hour)),
		}
	}

	// 1. /api/phonebook must NOT leak sip_secret.
	req := httptest.NewRequest(http.MethodGet, "/api/phonebook", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.AddCookie(cookieFor("1002"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/phonebook, got %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret1001") || strings.Contains(rec.Body.String(), "sip_secret") {
		t.Fatalf("expected /api/phonebook to redact sip_secret, got: %s", rec.Body.String())
	}

	// 2. User 1002 cannot delete 1001's speed dial or system speed dial.
	sdID, err := st.CreateSpeedDial(store.SpeedDial{Code: "*11", OwnerExt: "1001", Destination: "1002", Label: "Boss"})
	if err != nil {
		t.Fatalf("CreateSpeedDial failed: %v", err)
	}
	form := url.Values{"id": {strconv.FormatInt(sdID, 10)}}
	req = httptest.NewRequest(http.MethodPost, "/speeddials/delete", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "127.0.0.1:12345"
	req.AddCookie(cookieFor("1002"))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 deleting another user's speed dial, got %d", rec.Code)
	}

	// 3. User 1002 cannot create company phonebook entry or delete 1001's personal contact.
	pbID, err := st.CreatePhoneBookEntry(store.PhoneBookEntry{OwnerExt: "1001", FirstName: "Alice", PhoneNumber: "5551212"})
	if err != nil {
		t.Fatalf("CreatePhoneBookEntry failed: %v", err)
	}
	form = url.Values{"id": {strconv.FormatInt(pbID, 10)}}
	req = httptest.NewRequest(http.MethodPost, "/phonebook/delete", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "127.0.0.1:12345"
	req.AddCookie(cookieFor("1002"))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 deleting another user's phonebook entry, got %d", rec.Code)
	}

	// 4. User 1002 cannot view another extension's parked calls.
	req = httptest.NewRequest(http.MethodGet, "/api/parked?ext=1001", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.AddCookie(cookieFor("1002"))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 viewing parked calls for another extension, got %d", rec.Code)
	}

	// 5. location_admin cannot escalate a user to system_owner.
	_, err = st.CreateExtension(store.Extension{Number: "1003", Role: "location_admin", SIPSecret: "secret1003", Enabled: true})
	if err != nil {
		t.Fatalf("CreateExtension failed: %v", err)
	}
	form = url.Values{"number": {"1004"}, "role": {"system_owner"}, "sip_secret": {"secret1004"}}
	req = httptest.NewRequest(http.MethodPost, "/extensions/create", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "127.0.0.1:12345"
	req.AddCookie(cookieFor("1003"))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for location_admin creating system_owner, got %d", rec.Code)
	}

	// 6. GET /logout is rejected; POST /logout redirects.
	req = httptest.NewRequest(http.MethodGet, "/logout", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET /logout, got %d", rec.Code)
	}

	// 7. POST /api/me/totp/disable requires current password or valid TOTP code.
	req = httptest.NewRequest(http.MethodPost, "/api/me/totp/disable", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.AddCookie(cookieFor("1001"))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unverified totp disable, got %d", rec.Code)
	}

	// 8. System owner can update phone/email templates and provision a phone by vendor+model without template_id.
	tpls, err := st.ListPhoneTemplates()
	if err != nil || len(tpls) == 0 {
		t.Fatalf("ListPhoneTemplates failed: %v", err)
	}
	form = url.Values{
		"id":          {strconv.FormatInt(tpls[0].ID, 10)},
		"name":        {tpls[0].Name + " Updated"},
		"vendor":      {tpls[0].Vendor},
		"model":       {tpls[0].Model},
		"config_body": {tpls[0].ConfigBody},
	}
	req = httptest.NewRequest(http.MethodPost, "/templates/phone/update", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "127.0.0.1:12345"
	req.AddCookie(cookieFor("1001"))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 updating phone template, got %d: %s", rec.Code, rec.Body.String())
	}

	ext1001, _ := st.GetExtensionByNumber("1001")
	form = url.Values{
		"mac":           {"00:15:65:AA:BB:CC"},
		"vendor":        {"poly"},
		"model":         {"VVX"},
		"extension_id":  {strconv.FormatInt(ext1001.ID, 10)},
		"blf_keys_json": {`[{"key":1,"type":"blf","value":"1002","label":"Reception"}]`},
	}
	req = httptest.NewRequest(http.MethodPost, "/phones/create", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "127.0.0.1:12345"
	req.AddCookie(cookieFor("1001"))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 provisioning Poly phone by vendor/model, got %d: %s", rec.Code, rec.Body.String())
	}
	phone, _, tmpl, err := st.GetProvisionedPhoneByMAC("001565aabbcc")
	if err != nil || phone.Vendor != "poly" || tmpl.Vendor != "poly" {
		t.Fatalf("expected Poly phone & template, got phone=%+v tmpl=%+v err=%v", phone, tmpl, err)
	}
}
