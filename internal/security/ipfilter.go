package security

import (
	"net"
	"strings"
)

// IPRule represents a persisted IP/CIDR access rule.
type IPRule struct {
	ID          int64  `json:"id"`
	CIDR        string `json:"cidr"`
	Action      string `json:"action"` // allow, block, admin_allow
	Description string `json:"description"`
}

var knownScannerUAs = []string{
	"friendly-scanner",
	"sipvicious",
	"sipcli",
	"sundayddr",
	"iwar",
	"vaxsipuseragent",
	"sipsak",
	"sip-scan",
}

// IsKnownScannerUA returns true if a SIP User-Agent header matches common toll-fraud scanners.
func IsKnownScannerUA(ua string) bool {
	low := strings.ToLower(strings.TrimSpace(ua))
	if low == "" {
		return false
	}
	for _, sig := range knownScannerUAs {
		if strings.Contains(low, sig) {
			return true
		}
	}
	return false
}

// MatchCIDR checks whether ipStr matches ruleCIDR (which may be a bare IP or CIDR).
func MatchCIDR(ipStr, ruleCIDR string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil {
		return false
	}
	rule := strings.TrimSpace(ruleCIDR)
	if !strings.Contains(rule, "/") {
		target := net.ParseIP(rule)
		return target != nil && target.Equal(ip)
	}
	_, ipNet, err := net.ParseCIDR(rule)
	if err != nil {
		return false
	}
	return ipNet.Contains(ip)
}

// IsSIPAllowed evaluates an incoming SIP source IP against allow/block rules.
// Explicit allow rules take precedence; otherwise any matching block rule denies access.
func IsSIPAllowed(ipStr string, rules []IPRule) bool {
	for _, r := range rules {
		if r.Action == "allow" && MatchCIDR(ipStr, r.CIDR) {
			return true
		}
	}
	for _, r := range rules {
		if r.Action == "block" && MatchCIDR(ipStr, r.CIDR) {
			return false
		}
	}
	return true
}

// IsAdminAllowed evaluates an HTTP Admin Console client IP against admin_allow rules.
// Loopback addresses are always allowed; if no admin_allow rules exist, all IPs are allowed.
func IsAdminAllowed(ipStr string, rules []IPRule) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip != nil && ip.IsLoopback() {
		return true
	}
	hasAdminRule := false
	for _, r := range rules {
		if r.Action == "admin_allow" {
			hasAdminRule = true
			if MatchCIDR(ipStr, r.CIDR) {
				return true
			}
		}
	}
	return !hasAdminRule
}
