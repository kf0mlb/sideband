package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"sideband/internal/security"
	"sideband/internal/store"
)

const (
	sessionCookieName  = "sideband_session"
	totpChallengeScope = "totp_challenge"
)

type loginAttemptState struct {
	failures  int
	windowEnd time.Time
}

type loginRateLimiter struct {
	mu       sync.Mutex
	maxFails int
	window   time.Duration
	attempts map[string]*loginAttemptState
}

func newLoginRateLimiter(maxFails int, window time.Duration) *loginRateLimiter {
	return &loginRateLimiter{
		maxFails: maxFails,
		window:   window,
		attempts: make(map[string]*loginAttemptState),
	}
}

func (l *loginRateLimiter) isBlocked(ip string) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.attempts[ip]
	if !ok {
		return false
	}
	if time.Now().After(st.windowEnd) {
		delete(l.attempts, ip)
		return false
	}
	return st.failures >= l.maxFails
}

func (l *loginRateLimiter) recordFailure(ip string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	st, ok := l.attempts[ip]
	if !ok || now.After(st.windowEnd) {
		l.attempts[ip] = &loginAttemptState{failures: 1, windowEnd: now.Add(l.window)}
		return
	}
	st.failures++
}

func (l *loginRateLimiter) clear(ip string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	delete(l.attempts, ip)
	l.mu.Unlock()
}

func clientIPFromRequest(r *http.Request) string {
	ip := r.RemoteAddr
	if h, _, err := net.SplitHostPort(ip); err == nil {
		ip = h
	}
	return ip
}

func isHTTPSRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// verifyExtensionPassword checks bcrypt WebPasswordHash when set, or constant-time SIPSecret fallback for legacy accounts.
func verifyExtensionPassword(ext *store.Extension, password string) bool {
	if ext == nil || !ext.Enabled {
		return false
	}
	if ext.WebPasswordHash != "" {
		return bcrypt.CompareHashAndPassword([]byte(ext.WebPasswordHash), []byte(password)) == nil
	}
	return subtle.ConstantTimeCompare([]byte(ext.SIPSecret), []byte(password)) == 1
}

// hashWebPassword hashes a plaintext web password with bcrypt.
func hashWebPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

const secretAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"

func generateRandomSecret(length int) (string, error) {
	max := big.NewInt(int64(len(secretAlphabet)))
	out := make([]byte, length)
	for i := 0; i < length; i++ {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("generate random secret: %w", err)
		}
		out[i] = secretAlphabet[n.Int64()]
	}
	return string(out), nil
}

func generateSIPSecret() (string, error) {
	return generateRandomSecret(24)
}

func generateWebPassword() (string, error) {
	return generateRandomSecret(16)
}

func newSessionSecret() []byte {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b
}

func (s *Server) signSession(extNumber string, exp time.Time) string {
	payload := fmt.Sprintf("%s|%d", extNumber, exp.Unix())
	mac := hmac.New(sha256.New, s.sessionSecret)
	_, _ = mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	return payload + "|" + sig
}

func (s *Server) verifySession(token string) (string, bool) {
	parts := strings.Split(token, "|")
	if len(parts) != 3 {
		return "", false
	}
	ext, expStr, sig := parts[0], parts[1], parts[2]
	expUnix, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > expUnix {
		return "", false
	}
	payload := ext + "|" + expStr
	mac := hmac.New(sha256.New, s.sessionSecret)
	_, _ = mac.Write([]byte(payload))
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(strings.ToLower(sig)), []byte(expected)) {
		return "", false
	}
	return ext, true
}

func (s *Server) currentExtension(r *http.Request) (*store.Extension, bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return nil, false
	}
	extNum, ok := s.verifySession(c.Value)
	if !ok {
		return nil, false
	}
	ext, err := s.store.GetExtensionByNumber(extNum)
	if err != nil || !ext.Enabled {
		return nil, false
	}
	return ext, true
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = s.tmpl.ExecuteTemplate(w, "login.html", nil)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	clientIP := clientIPFromRequest(r)
	if s.loginLimiter.isBlocked(clientIP) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusTooManyRequests)
		_ = s.tmpl.ExecuteTemplate(w, "login.html", map[string]any{
			"Error": "Too many failed login attempts. Please wait a few minutes and try again.",
		})
		return
	}

	// Step 2 of 2FA login: verify signed TOTP challenge token + 6-digit TOTP code.
	if challenge := strings.TrimSpace(r.FormValue("totp_challenge")); challenge != "" {
		extNum, ok := s.verifyScopedToken(totpChallengeScope, challenge)
		totpCode := strings.TrimSpace(r.FormValue("totp_code"))
		ext, err := s.store.GetExtensionByNumber(extNum)
		if !ok || err != nil || !ext.Enabled || !ext.TOTPEnabled || !security.VerifyTOTP(ext.TOTPSecret, totpCode, time.Now()) {
			s.loginLimiter.recordFailure(clientIP)
			s.store.InsertEventLog("warn", "auth", fmt.Sprintf("Failed 2FA verification for ext %s from %s", extNum, clientIP))
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = s.tmpl.ExecuteTemplate(w, "login.html", map[string]any{
				"Error":         "Invalid 2FA verification code",
				"RequireTOTP":   ok && err == nil && ext.Enabled,
				"TOTPChallenge": challenge,
				"Extension":     extNum,
			})
			return
		}
		s.loginLimiter.clear(clientIP)
		s.setSessionCookie(w, r, ext.Number)
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	extNum := strings.TrimSpace(r.FormValue("extension"))
	secret := r.FormValue("password")
	ext, err := s.store.GetExtensionByNumber(extNum)
	if err != nil || !verifyExtensionPassword(ext, secret) {
		s.loginLimiter.recordFailure(clientIP)
		s.store.InsertEventLog("warn", "auth", fmt.Sprintf("Failed web login for ext %s from %s", extNum, clientIP))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = s.tmpl.ExecuteTemplate(w, "login.html", map[string]any{
			"Error": "Invalid extension or password",
		})
		return
	}

	if ext.TOTPEnabled && ext.TOTPSecret != "" {
		challenge := s.signScopedToken(totpChallengeScope, ext.Number, time.Now().Add(5*time.Minute))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = s.tmpl.ExecuteTemplate(w, "login.html", map[string]any{
			"RequireTOTP":   true,
			"TOTPChallenge": challenge,
			"Extension":     ext.Number,
		})
		return
	}

	s.loginLimiter.clear(clientIP)
	s.setSessionCookie(w, r, ext.Number)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, extNum string) {
	exp := time.Now().Add(24 * time.Hour)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    s.signSession(extNum, exp),
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) signScopedToken(scope, subject string, exp time.Time) string {
	payload := fmt.Sprintf("%s|%s|%d", scope, subject, exp.Unix())
	mac := hmac.New(sha256.New, s.sessionSecret)
	_, _ = mac.Write([]byte(payload))
	return payload + "|" + hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) verifyScopedToken(scope, token string) (string, bool) {
	parts := strings.Split(token, "|")
	if len(parts) != 4 || parts[0] != scope {
		return "", false
	}
	subject, expStr, sig := parts[1], parts[2], parts[3]
	expUnix, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > expUnix {
		return "", false
	}
	payload := scope + "|" + subject + "|" + expStr
	mac := hmac.New(sha256.New, s.sessionSecret)
	_, _ = mac.Write([]byte(payload))
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(strings.ToLower(sig)), []byte(expected)) {
		return "", false
	}
	return subject, true
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.currentExtension(r); !ok {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

func (s *Server) requirePerm(perm security.Permission, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ext, ok := s.currentExtension(r)
		if !ok {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if !security.HasPermission(security.Role(ext.Role), perm) {
			http.Error(w, "Forbidden: insufficient role permissions", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func (s *Server) handleAPISetMyPassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ext, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	currentPass := r.FormValue("current_password")
	newPass := r.FormValue("new_password")
	if !verifyExtensionPassword(ext, currentPass) {
		http.Error(w, "current password is incorrect", http.StatusForbidden)
		return
	}
	if len(newPass) < 8 {
		http.Error(w, "new password must be at least 8 characters", http.StatusBadRequest)
		return
	}
	hash, err := hashWebPassword(newPass)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := s.store.SetExtensionWebPassword(ext.Number, hash); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.store.InsertAuditLog(ext.Number, "change_web_password", "extension:"+ext.Number, "Updated hashed web password")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (s *Server) handleAPITOTPSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ext, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	secret, err := security.GenerateTOTPSecret()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := s.store.SetExtensionTOTP(ext.Number, secret, false); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"secret": secret,
		"uri":    security.TOTPAuthURI("Sideband PBX", ext.Number, secret),
	})
}

func (s *Server) handleAPITOTPEnable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ext, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	code := strings.TrimSpace(r.FormValue("code"))
	if ext.TOTPSecret == "" || !security.VerifyTOTP(ext.TOTPSecret, code, time.Now()) {
		http.Error(w, "invalid 2FA verification code", http.StatusBadRequest)
		return
	}
	if err := s.store.SetExtensionTOTP(ext.Number, ext.TOTPSecret, true); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.store.InsertAuditLog(ext.Number, "enable_2fa", "extension:"+ext.Number, "Enabled TOTP 2FA")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (s *Server) handleAPITOTPDisable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ext, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	curPass := r.FormValue("current_password")
	code := strings.TrimSpace(r.FormValue("code"))
	verified := (curPass != "" && verifyExtensionPassword(ext, curPass)) ||
		(code != "" && ext.TOTPSecret != "" && security.VerifyTOTP(ext.TOTPSecret, code, time.Now()))
	if !verified {
		http.Error(w, "current password or valid 2FA code required to disable 2FA", http.StatusForbidden)
		return
	}
	if err := s.store.SetExtensionTOTP(ext.Number, "", false); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.store.InsertAuditLog(ext.Number, "disable_2fa", "extension:"+ext.Number, "Disabled TOTP 2FA")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// generateSIPAuthID returns a random SIP digest username.
func generateSIPAuthID() (string, error) { return store.GenerateSIPAuthID() }
