package sip

import (
	"sync"
	"time"
)

// AuthRateLimiter tracks failed SIP authentication attempts per source IP
// to mitigate brute-force and toll-fraud scanners.
type AuthRateLimiter struct {
	mu          sync.Mutex
	maxPerMin   int
	failures    map[string][]time.Time
	blockedTill map[string]time.Time
}

// NewAuthRateLimiter creates a per-IP auth rate limiter.
func NewAuthRateLimiter(maxPerMin int) *AuthRateLimiter {
	if maxPerMin <= 0 {
		maxPerMin = 30
	}
	return &AuthRateLimiter{
		maxPerMin:   maxPerMin,
		failures:    make(map[string][]time.Time),
		blockedTill: make(map[string]time.Time),
	}
}

// IsBlocked returns true if the IP is currently in a cooldown window.
func (r *AuthRateLimiter) IsBlocked(ip string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	until, ok := r.blockedTill[ip]
	if !ok {
		return false
	}
	if time.Now().After(until) {
		delete(r.blockedTill, ip)
		return false
	}
	return true
}

// RecordFailure records a failed auth attempt and blocks the IP for 5 minutes if threshold is exceeded.
func (r *AuthRateLimiter) RecordFailure(ip string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-1 * time.Minute)

	recent := r.failures[ip][:0]
	for _, t := range r.failures[ip] {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	recent = append(recent, now)
	r.failures[ip] = recent

	if len(recent) >= r.maxPerMin {
		r.blockedTill[ip] = now.Add(5 * time.Minute)
		delete(r.failures, ip)
		return true
	}
	return false
}
