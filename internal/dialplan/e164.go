package dialplan

import (
	"fmt"
	"strings"
	"unicode"
)

// NormalizeE164 converts a dialed or caller number into E.164 format using defaultCC (e.g. "1" for NANP).
// Internal short extensions (e.g. 3-6 digits) are returned unchanged unless forceE164 is true.
func NormalizeE164(raw, defaultCC string, forceE164 bool) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if defaultCC == "" {
		defaultCC = "1"
	}

	hasPlus := strings.HasPrefix(s, "+")
	var digits strings.Builder
	for _, r := range s {
		if unicode.IsDigit(r) {
			digits.WriteRune(r)
		}
	}
	d := digits.String()
	if d == "" {
		return s
	}

	if !forceE164 && !hasPlus && len(d) <= 6 {
		return d
	}
	if hasPlus {
		return "+" + d
	}
	if strings.HasPrefix(d, "011") && len(d) > 3 {
		return "+" + d[3:]
	}
	if defaultCC == "1" {
		if len(d) == 10 {
			return "+1" + d
		}
		if len(d) == 11 && strings.HasPrefix(d, "1") {
			return "+" + d
		}
	}
	if strings.HasPrefix(d, defaultCC) && len(d) >= 10 {
		return "+" + d
	}
	return "+" + defaultCC + d
}

// CountryRule defines an allow or block rule for a country calling code (e.g. "1", "44", "252").
type CountryRule struct {
	CountryCode string `json:"country_code"`
	Action      string `json:"action"` // "allow" or "block"
	Description string `json:"description"`
}

// CheckCountryAllowed evaluates an E.164 number against country rules.
// If any allow rules exist, the number must match an allow rule and not match a block rule.
// If only block rules exist, any number not matching a block rule is allowed.
func CheckCountryAllowed(e164 string, rules []CountryRule) error {
	if !strings.HasPrefix(e164, "+") {
		return nil
	}
	digits := e164[1:]

	hasAllowRules := false
	for _, r := range rules {
		if strings.EqualFold(r.Action, "allow") {
			hasAllowRules = true
			break
		}
	}

	// Longest-prefix match for block rules first.
	for _, r := range rules {
		if strings.EqualFold(r.Action, "block") && r.CountryCode != "" && strings.HasPrefix(digits, r.CountryCode) {
			return fmt.Errorf("country code +%s is blocked (%s)", r.CountryCode, r.Description)
		}
	}

	if !hasAllowRules {
		return nil
	}

	for _, r := range rules {
		if strings.EqualFold(r.Action, "allow") && r.CountryCode != "" && strings.HasPrefix(digits, r.CountryCode) {
			return nil
		}
	}
	return fmt.Errorf("destination %s is not in allowed country codes", e164)
}
