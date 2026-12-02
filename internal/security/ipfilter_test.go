package security

import "testing"

func TestIPFilterAndScannerDetection(t *testing.T) {
	rules := []IPRule{
		{CIDR: "10.0.0.0/8", Action: "allow"},
		{CIDR: "203.0.113.0/24", Action: "block"},
		{CIDR: "192.168.1.50", Action: "admin_allow"},
	}

	if !IsSIPAllowed("10.1.2.3", rules) {
		t.Fatalf("expected 10.1.2.3 allowed")
	}
	if IsSIPAllowed("203.0.113.42", rules) {
		t.Fatalf("expected 203.0.113.42 blocked")
	}
	if !IsAdminAllowed("127.0.0.1", rules) || !IsAdminAllowed("192.168.1.50", rules) {
		t.Fatalf("expected loopback and 192.168.1.50 admin allowed")
	}
	if IsAdminAllowed("8.8.8.8", rules) {
		t.Fatalf("expected 8.8.8.8 rejected from admin console")
	}
	if !IsKnownScannerUA("friendly-scanner") || IsKnownScannerUA("Yealink SIP-T54W") {
		t.Fatalf("unexpected scanner UA classification")
	}
}
