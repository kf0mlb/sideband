package sip

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
	"time"
)

func TestRegistrarMultiContactAndDigest(t *testing.T) {
	r := NewRegistrar()
	r.Register(ContactBinding{
		Extension:  "1001",
		ContactURI: "sip:1001@10.0.0.5:5060",
		ExpiresAt:  time.Now().Add(time.Minute),
	}, 2)
	r.Register(ContactBinding{
		Extension:  "1001",
		ContactURI: "webrtc:1001",
		IsWebRTC:   true,
		ExpiresAt:  time.Now().Add(time.Minute),
	}, 2)

	got := r.Lookup("1001")
	if len(got) != 2 {
		t.Fatalf("expected 2 contacts for 1001, got %d", len(got))
	}

	nonce := r.IssueNonce()
	realm := "sideband.local"
	uri := "sip:sideband.local"
	ha1 := md5Test("1001:" + realm + ":secret1001")
	ha2 := md5Test("REGISTER:" + uri)
	resp := md5Test(fmt.Sprintf("%s:%s:%s", ha1, nonce, ha2))
	hdr := fmt.Sprintf(`Digest username="1001", realm="%s", nonce="%s", uri="%s", response="%s"`, realm, nonce, uri, resp)

	user, ok := r.VerifyDigest(hdr, "REGISTER", "secret1001")
	if !ok || user != "1001" {
		t.Fatalf("VerifyDigest failed: user=%q ok=%v", user, ok)
	}
	// Legacy qop-less nonce must be single-use (replay rejected).
	if _, replayOK := r.VerifyDigest(hdr, "REGISTER", "secret1001"); replayOK {
		t.Fatalf("expected legacy qop-less digest replay to fail")
	}
}

func TestVerifyDigestQopAuthAndNCMonotonicity(t *testing.T) {
	r := NewRegistrar()
	nonce := r.IssueNonce()
	realm := "sideband.local"
	uri := "sip:sideband.local"
	cnonce := "abcdef01"
	ha1 := md5Test("1001:" + realm + ":secret1001")
	ha2 := md5Test("REGISTER:" + uri)

	makeHdr := func(nc, qop string) string {
		resp := md5Test(fmt.Sprintf("%s:%s:%s:%s:%s:%s", ha1, nonce, nc, cnonce, qop, ha2))
		return fmt.Sprintf(`Digest username="1001", realm="%s", nonce="%s", uri="%s", qop=%s, nc=%s, cnonce="%s", response="%s"`,
			realm, nonce, uri, qop, nc, cnonce, resp)
	}

	if _, ok := r.VerifyDigestRequest(makeHdr("00000001", "auth"), "REGISTER", uri, realm, "secret1001"); !ok {
		t.Fatalf("expected nc=00000001 to succeed")
	}
	// Replaying nc=00000001 must fail.
	if _, ok := r.VerifyDigestRequest(makeHdr("00000001", "auth"), "REGISTER", uri, realm, "secret1001"); ok {
		t.Fatalf("expected replayed nc=00000001 to fail")
	}
	// Advancing nc=00000002 must succeed.
	if _, ok := r.VerifyDigestRequest(makeHdr("00000002", "auth"), "REGISTER", uri, realm, "secret1001"); !ok {
		t.Fatalf("expected nc=00000002 to succeed")
	}
	// Unsupported qop or mismatched URI must fail.
	if _, ok := r.VerifyDigestRequest(makeHdr("00000003", "auth-int"), "REGISTER", uri, realm, "secret1001"); ok {
		t.Fatalf("expected unsupported qop=auth-int to fail")
	}
	if _, ok := r.VerifyDigestRequest(makeHdr("00000003", "auth"), "REGISTER", "sip:other.local", realm, "secret1001"); ok {
		t.Fatalf("expected mismatched Request-URI to fail")
	}
}

func md5Test(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func sha256Test(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestVerifyDigestSHA256(t *testing.T) {
	r := NewRegistrar()
	nonce := r.IssueNonce()
	realm := "sideband.local"
	uri := "sip:sideband.local"
	cnonce := "11223344"
	nc := "00000001"
	ha1 := sha256Test("1001:" + realm + ":secret1001")
	ha2 := sha256Test("REGISTER:" + uri)
	resp := sha256Test(fmt.Sprintf("%s:%s:%s:%s:auth:%s", ha1, nonce, nc, cnonce, ha2))
	hdr := fmt.Sprintf(`Digest username="1001", realm="%s", nonce="%s", uri="%s", algorithm=SHA-256, qop=auth, nc=%s, cnonce="%s", response="%s"`,
		realm, nonce, uri, nc, cnonce, resp)

	if user, ok := r.VerifyDigestRequest(hdr, "REGISTER", uri, realm, "secret1001"); !ok || user != "1001" {
		t.Fatalf("expected SHA-256 digest auth to succeed, got user=%q ok=%v", user, ok)
	}
}

func TestExtractSIPMAC(t *testing.T) {
	cases := []struct {
		macHdr string
		ua     string
		want   string
	}{
		{"0c:38:3e:3b:20:df", "Fanvil X3U 2.4.12.1", "0c383e3b20df"},
		{"", "Fanvil X3U 2.4.12.1 0c383e3b20df", "0c383e3b20df"},
		{"", "Yealink SIP-T54W 96.86.0.70 80:5E:C0:11:22:33", "805ec0112233"},
		{"", "MicroSIP/3.21.3", ""},
	}
	for _, tc := range cases {
		if got := extractSIPMAC(tc.macHdr, tc.ua); got != tc.want {
			t.Fatalf("extractSIPMAC(%q, %q) = %q, want %q", tc.macHdr, tc.ua, got, tc.want)
		}
	}
}
