package sip

import (
	"crypto/md5"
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
}

func md5Test(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}
