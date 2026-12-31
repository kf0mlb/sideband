package sip

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strconv"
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
	MAC        string    `json:"mac,omitempty"`
	IsWebRTC   bool      `json:"is_webrtc"`
	ExpiresAt  time.Time `json:"expires_at"`
}

type nonceState struct {
	expiresAt time.Time
	maxNC     uint32
	opaque    string
}

// Registrar manages multi-device SIP and WebRTC registrations in memory.
type Registrar struct {
	mu        sync.RWMutex
	bindings  map[string][]ContactBinding
	nonces    map[string]*nonceState
	stopCh    chan struct{}
	closeOnce sync.Once
}

// NewRegistrar creates an in-memory Registrar and starts background expiration cleanup.
func NewRegistrar() *Registrar {
	r := &Registrar{
		bindings: make(map[string][]ContactBinding),
		nonces:   make(map[string]*nonceState),
		stopCh:   make(chan struct{}),
	}
	go r.reapLoop()
	return r
}

// Close stops the background expiration goroutine.
func (r *Registrar) Close() {
	r.closeOnce.Do(func() {
		close(r.stopCh)
	})
}

func (r *Registrar) reapLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.stopCh:
			return
		case <-ticker.C:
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
			for nonce, st := range r.nonces {
				if now.After(st.expiresAt) {
					delete(r.nonces, nonce)
				}
			}
			r.mu.Unlock()
		}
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
	r.nonces[nonce] = &nonceState{expiresAt: time.Now().Add(2 * time.Minute)}
	r.mu.Unlock()
	return nonce
}

// VerifyDigest checks an RFC 2617 MD5 Digest Authorization header against password.
func (r *Registrar) VerifyDigest(authHeader, method, password string) (username string, ok bool) {
	return r.VerifyDigestRequest(authHeader, method, "", "", password)
}

// VerifyDigestRequest checks an RFC 2617/3261 MD5 Digest header against password,
// enforcing nonce expiry, nc monotonicity (replay protection), qop="auth", and optional realm/URI matching.
func (r *Registrar) VerifyDigestRequest(authHeader, method, requestURI, expectedRealm, password string) (username string, ok bool) {
	params := parseDigestParams(authHeader)
	user := params["username"]
	realm := params["realm"]
	nonce := params["nonce"]
	uri := params["uri"]
	resp := params["response"]
	if user == "" || realm == "" || nonce == "" || uri == "" || resp == "" {
		return user, false
	}
	if expectedRealm != "" && realm != expectedRealm {
		return user, false
	}
	if requestURI != "" && !digestURIMatches(uri, requestURI) {
		return user, false
	}
	alg := strings.ToUpper(strings.TrimSpace(params["algorithm"]))
	var hashFn func(string) string
	switch alg {
	case "", "MD5":
		hashFn = md5Hex
	case "SHA-256":
		hashFn = sha256Hex
	default:
		return user, false
	}

	ha1 := hashFn(fmt.Sprintf("%s:%s:%s", user, realm, password))
	ha2 := hashFn(fmt.Sprintf("%s:%s", method, uri))

	qop := params["qop"]
	var expected string
	var ncVal uint64
	if qop != "" {
		if !strings.EqualFold(qop, "auth") {
			return user, false
		}
		nc := params["nc"]
		cnonce := params["cnonce"]
		if nc == "" || cnonce == "" {
			return user, false
		}
		parsedNC, err := strconv.ParseUint(nc, 16, 32)
		if err != nil || parsedNC == 0 {
			return user, false
		}
		ncVal = parsedNC
		expected = hashFn(fmt.Sprintf("%s:%s:%s:%s:%s:%s", ha1, nonce, nc, cnonce, qop, ha2))
	} else {
		expected = hashFn(fmt.Sprintf("%s:%s:%s", ha1, nonce, ha2))
	}
	if !strings.EqualFold(expected, resp) {
		return user, false
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	st, validNonce := r.nonces[nonce]
	if !validNonce || time.Now().After(st.expiresAt) {
		return user, false
	}
	if st.opaque != "" && params["opaque"] != st.opaque {
		return user, false
	}
	if qop != "" {
		if uint32(ncVal) <= st.maxNC {
			return user, false
		}
		st.maxNC = uint32(ncVal)
	} else {
		// Single-use nonce when qop is omitted (RFC 2617 legacy mode).
		delete(r.nonces, nonce)
	}
	return user, true
}

func digestURIMatches(digestURI, reqURI string) bool {
	if digestURI == reqURI {
		return true
	}
	u1, err1 := url.Parse(digestURI)
	u2, err2 := url.Parse(reqURI)
	if err1 != nil || err2 != nil {
		return false
	}
	return strings.EqualFold(u1.Scheme, u2.Scheme) && strings.EqualFold(u1.Opaque, u2.Opaque) && strings.EqualFold(u1.Host, u2.Host)
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func isHexMAC12(s string) bool {
	if len(s) != 12 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func normalizeHexMAC(raw string) string {
	r := strings.NewReplacer(":", "", "-", "", ".", "", " ", "")
	norm := strings.ToLower(strings.TrimSpace(r.Replace(raw)))
	if isHexMAC12(norm) {
		return norm
	}
	return ""
}

// extractSIPMAC extracts a normalized 12-hex hardware MAC from a SIP MAC header or User-Agent.
func extractSIPMAC(macHeader, userAgent string) string {
	if m := normalizeHexMAC(macHeader); m != "" {
		return m
	}
	fields := strings.FieldsFunc(userAgent, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '/' || r == ';' || r == ',' || r == '(' || r == ')'
	})
	for _, f := range fields {
		if m := normalizeHexMAC(f); m != "" {
			return m
		}
	}
	return ""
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
