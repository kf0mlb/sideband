package dialplan

import "testing"

func TestNormalizeE164(t *testing.T) {
	cases := []struct {
		in    string
		force bool
		want  string
	}{
		{"1001", false, "1001"},
		{"(555) 234-5678", false, "+15552345678"},
		{"1-555-234-5678", false, "+15552345678"},
		{"+442079460958", false, "+442079460958"},
		{"011442079460958", false, "+442079460958"},
	}
	for _, tc := range cases {
		got := NormalizeE164(tc.in, "1", tc.force)
		if got != tc.want {
			t.Errorf("NormalizeE164(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCheckCountryAllowed(t *testing.T) {
	rules := []CountryRule{
		{CountryCode: "1", Action: "allow", Description: "US/Canada"},
		{CountryCode: "1900", Action: "block", Description: "Premium 900"},
		{CountryCode: "44", Action: "allow", Description: "UK"},
	}
	if err := CheckCountryAllowed("+15552345678", rules); err != nil {
		t.Fatalf("expected +15552345678 allowed, got %v", err)
	}
	if err := CheckCountryAllowed("+19005551234", rules); err == nil {
		t.Fatalf("expected +19005551234 blocked")
	}
	if err := CheckCountryAllowed("+442079460958", rules); err != nil {
		t.Fatalf("expected UK allowed, got %v", err)
	}
	if err := CheckCountryAllowed("+81312345678", rules); err == nil {
		t.Fatalf("expected +81 rejected when not in allow list")
	}
}
