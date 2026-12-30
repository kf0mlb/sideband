package security

import (
	"encoding/base32"
	"strings"
	"testing"
	"time"
)

func TestTOTPGenerateAndVerify(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret failed: %v", err)
	}
	if len(secret) < 16 {
		t.Fatalf("expected >= 16-char base32 secret, got %q", secret)
	}
	uri := TOTPAuthURI("Sideband PBX", "1001", secret)
	if !strings.HasPrefix(uri, "otpauth://totp/Sideband%20PBX:1001?") {
		t.Fatalf("unexpected otpauth URI: %s", uri)
	}

	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatalf("decode secret failed: %v", err)
	}
	now := time.Unix(1700000000, 0)
	code := computeHOTP(key, uint64(now.Unix()/30))
	if !VerifyTOTP(secret, code, now) {
		t.Fatalf("expected current TOTP code %s to verify", code)
	}
	// +/- 1 step skew should pass, +2 steps should fail.
	if !VerifyTOTP(secret, code, now.Add(30*time.Second)) {
		t.Fatalf("expected +1 step skew to verify")
	}
	if VerifyTOTP(secret, code, now.Add(90*time.Second)) {
		t.Fatalf("expected +3 step skew to fail")
	}
	if VerifyTOTP(secret, "000000", now) && code != "000000" {
		t.Fatalf("expected wrong TOTP code to fail")
	}
}
