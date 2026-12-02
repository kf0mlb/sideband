package sip

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"
)

// ContactBinding represents one active device registration for an extension.
type ContactBinding struct {
	Extension  string    `json:"extension"`
	ContactURI string    `json:"contact_uri"`
	SourceAddr string    `json:"source_addr"`
	Transport  string    `json:"transport"`
	UserAgent  string    `json:"user_agent"`
	IsWebRTC   bool      `json:"is_webrtc"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// Registrar manages multi-device SIP and WebRTC registrations in memory.
type Registrar struct {
	mu       sync.RWMutex
	bindings map[string][]ContactBinding
	nonces   map[string]time.Time
}

// NewRegistrar creates an in-memory Registrar and starts background expiration cleanup.
func NewRegistrar() *Registrar {
	r := &Registrar{
		bindings: make(map[string][]ContactBinding),
		nonces:   make(map[string]time.Time),
	}
	go r.reapLoop()
	return r
}

func (r *Registrar) reapLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		now := time.Now()
		r.mu.Lock()
		for ext, list := range r.bindings {
			kept := list[:0]
			for _, b := range list {
				if b.ExpiresAt.After(now) {
					kept = append(kept, b)
				}
			}
			if len(kept) == 0 {
				delete(r.bindings, ext)
			} else {
				r.bindings[ext] = kept
			}
		}
		for nonce, exp := range r.nonces {
			if now.After(exp) {
				delete(r.nonces, nonce)
			}
		}
		r.mu.Unlock()
	}
}

// Register adds or updates a contact binding for an extension, enforcing maxContacts.
func (r *Registrar) Register(b ContactBinding, maxContacts int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if maxContacts <= 0 {
		maxContacts = 5
	}
	list := r.bindings[b.Extension]
	now := time.Now()
	filtered := make([]ContactBinding, 0, len(list)+1)
	for _, existing := range list {
		if existing.ExpiresAt.After(now) && existing.ContactURI != b.ContactURI {
			filtered = append(filtered, existing)
		}
	}
	filtered = append(filtered, b)
	if len(filtered) > maxContacts {
		filtered = filtered[len(filtered)-maxContacts:]
	}
	r.bindings[b.Extension] = filtered
}

// Unregister removes a specific contact (or all contacts if contactURI == "*").
func (r *Registrar) Unregister(extension, contactURI string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if contactURI == "*" {
		delete(r.bindings, extension)
		return
	}
	list := r.bindings[extension]
	kept := make([]ContactBinding, 0, len(list))
	for _, b := range list {
		if b.ContactURI != contactURI {
			kept = append(kept, b)
		}
	}
	if len(kept) == 0 {
		delete(r.bindings, extension)
	} else {
		r.bindings[extension] = kept
	}
}

// Lookup returns all active, non-expired contact bindings for an extension.
func (r *Registrar) Lookup(extension string) []ContactBinding {
	r.mu.RLock()
	defer r.mu.RUnlock()
	now := time.Now()
	var out []ContactBinding
	for _, b := range r.bindings[extension] {
		if b.ExpiresAt.After(now) {
			out = append(out, b)
		}
	}
	return out
}

// AllBindings returns a snapshot of all active registrations for the Admin UI.
func (r *Registrar) AllBindings() []ContactBinding {
	r.mu.RLock()
	defer r.mu.RUnlock()
	now := time.Now()
	var out []ContactBinding
	for _, list := range r.bindings {
		for _, b := range list {
			if b.ExpiresAt.After(now) {
				out = append(out, b)
			}
		}
	}
	return out
}

// IssueNonce generates a short-lived SIP Digest nonce.
func (r *Registrar) IssueNonce() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	nonce := hex.EncodeToString(buf)
	r.mu.Lock()
	r.nonces[nonce] = time.Now().Add(2 * time.Minute)
	r.mu.Unlock()
	return nonce
}

// VerifyDigest checks an RFC 2617 MD5 Digest Authorization header against password.
func (r *Registrar) VerifyDigest(authHeader, method, password string) (username string, ok bool) {
	params := parseDigestParams(authHeader)
	user := params["username"]
	realm := params["realm"]
	nonce := params["nonce"]
	uri := params["uri"]
	resp := params["response"]
	if user == "" || realm == "" || nonce == "" || uri == "" || resp == "" {
		return user, false
	}

	r.mu.RLock()
	exp, validNonce := r.nonces[nonce]
	r.mu.RUnlock()
	if !validNonce || time.Now().After(exp) {
		return user, false
	}

	ha1 := md5Hex(fmt.Sprintf("%s:%s:%s", user, realm, password))
	ha2 := md5Hex(fmt.Sprintf("%s:%s", method, uri))

	var expected string
	if qop := params["qop"]; qop != "" {
		nc := params["nc"]
		cnonce := params["cnonce"]
		expected = md5Hex(fmt.Sprintf("%s:%s:%s:%s:%s:%s", ha1, nonce, nc, cnonce, qop, ha2))
	} else {
		expected = md5Hex(fmt.Sprintf("%s:%s:%s", ha1, nonce, ha2))
	}
	return user, strings.EqualFold(expected, resp)
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func parseDigestParams(header string) map[string]string {
	out := make(map[string]string)
	h := strings.TrimSpace(header)
	if idx := strings.IndexByte(h, ' '); idx > 0 {
		h = h[idx+1:]
	}
	for _, part := range strings.Split(h, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v := strings.Trim(strings.TrimSpace(kv[1]), `"`)
		out[k] = v
	}
	return out
}
