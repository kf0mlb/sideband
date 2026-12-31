package sip

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/google/uuid"

	"sideband/internal/config"
	"sideband/internal/dialplan"
	"sideband/internal/media"
	"sideband/internal/notify"
	"sideband/internal/security"
	"sideband/internal/storage"
	"sideband/internal/store"
	"sideband/internal/webrtc"
)

// ActiveCall represents a live B2BUA call bridging two legs (SIP or WebRTC).
type ActiveCall struct {
	ID                  string
	Direction           string
	FromNumber          string
	ToNumber            string
	FromDID             string
	DIDCalled           string
	RoutePath           string
	IVROption           string
	AnsweredBy          string
	HangupBy            string
	TrunkName           string
	LocationID          int64
	LocationName        string
	CallerDisplayPrefix string
	StartedAt           time.Time
	AnsweredAt          *time.Time

	Relay           *media.RelaySession
	Recorder        *media.CallRecorder
	RecordingActive bool
	RecordingLocked bool
	LegAServer      *sipgo.DialogServerSession
	LegBClient      *sipgo.DialogClientSession
	LegAWebRTC      string // extension if Leg A is WebRTC
	LegBWebRTC      string // extension if Leg B is WebRTC
	LegASDESInline  string // non-empty if Leg A offered SDES-SRTP
	LegASDESTag     string // matched a=crypto tag from Leg A offer
	LegAOffer       *media.SDPMediaOffer
	PrivacyBlocked  bool
	holdMOHCancel   context.CancelFunc
	OnEndWebRTC     func()
	CancelFunc      context.CancelFunc

	mu     sync.Mutex
	closed bool
}

func (c *ActiveCall) appendRoute(step string) {
	if step == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.RoutePath == "" {
		c.RoutePath = step
	} else if !strings.Contains(c.RoutePath, step) {
		c.RoutePath += " -> " + step
	}
}

// ActiveCallSummary is a JSON-friendly snapshot for the Admin UI.
type ActiveCallSummary struct {
	ID         string    `json:"id"`
	Direction  string    `json:"direction"`
	FromNumber string    `json:"from_number"`
	ToNumber   string    `json:"to_number"`
	StartedAt  time.Time `json:"started_at"`
	Answered   bool      `json:"answered"`
}

// Server is the Sideband SIP Server, Registrar, and B2BUA engine.
type Server struct {
	cfgMu     sync.RWMutex
	cfg       config.Config
	store     *store.Store
	registrar *Registrar
	limiter   *AuthRateLimiter
	pool      *media.PortPool
	hub       *webrtc.Hub
	blf       *BLFManager
	tracker   *AgentTracker
	s3        *storage.S3Client

	ua       *sipgo.UserAgent
	srv      *sipgo.Server
	client   *sipgo.Client
	dialogUA *sipgo.DialogUA

	mu           sync.RWMutex
	activeCalls  map[string]*ActiveCall
	dialogToCall map[string]*ActiveCall
	conferences  map[string]*media.ConferenceRoom
	parkedCalls  map[string]*ParkedCall
	hotdesks     map[string]string // hostExt -> userExt
	tlsOverride  *tls.Config
}

// SetTLSConfig overrides the SIP TLS certificate config (e.g., with ACME autocert).
func (s *Server) SetTLSConfig(cfg *tls.Config) {
	s.tlsOverride = cfg
}

// UpdateConfig atomically updates runtime settings (recording, S3, SMTP, STT, codecs, etc.)
// saved via the Web Admin Console without requiring a process restart.
func (s *Server) UpdateConfig(cfg config.Config) {
	s3Client := storage.NewS3Client(storage.S3Config{
		Endpoint:  cfg.S3Endpoint,
		Bucket:    cfg.S3Bucket,
		Region:    cfg.S3Region,
		AccessKey: cfg.S3AccessKey,
		SecretKey: cfg.S3SecretKey,
	})
	s.cfgMu.Lock()
	s.cfg = cfg
	s.s3 = s3Client
	s.cfgMu.Unlock()
}

func (s *Server) currentConfig() config.Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg
}

func (s *Server) currentS3() *storage.S3Client {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.s3
}

// NewServer creates and wires the SIP Server and B2BUA.
func NewServer(cfg config.Config, st *store.Store, pool *media.PortPool, hub *webrtc.Hub) (*Server, error) {
	ua, err := sipgo.NewUA(sipgo.WithUserAgent("SidebandPBX/0.1"))
	if err != nil {
		return nil, fmt.Errorf("create sip ua: %w", err)
	}
	srv, err := sipgo.NewServer(ua)
	if err != nil {
		return nil, fmt.Errorf("create sip server: %w", err)
	}
	client, err := sipgo.NewClient(ua)
	if err != nil {
		return nil, fmt.Errorf("create sip client: %w", err)
	}

	advIP := cfg.ExternalIP
	if advIP == "" {
		advIP = detectLocalIP()
	}

	dialogUA := &sipgo.DialogUA{
		Client:         client,
		RewriteContact: true,
		ContactHDR: sip.ContactHeader{
			Address: sip.Uri{
				User: "sideband",
				Host: advIP,
				Port: 5060,
			},
		},
	}

	s3 := storage.NewS3Client(storage.S3Config{
		Endpoint:  cfg.S3Endpoint,
		Bucket:    cfg.S3Bucket,
		Region:    cfg.S3Region,
		AccessKey: cfg.S3AccessKey,
		SecretKey: cfg.S3SecretKey,
	})

	s := &Server{
		cfg:          cfg,
		store:        st,
		registrar:    NewRegistrar(),
		limiter:      NewAuthRateLimiter(cfg.AuthRateLimitPerMin),
		pool:         pool,
		hub:          hub,
		tracker:      NewAgentTracker(),
		s3:           s3,
		ua:           ua,
		srv:          srv,
		client:       client,
		dialogUA:     dialogUA,
		activeCalls:  make(map[string]*ActiveCall),
		dialogToCall: make(map[string]*ActiveCall),
		conferences:  make(map[string]*media.ConferenceRoom),
		parkedCalls:  make(map[string]*ParkedCall),
		hotdesks:     make(map[string]string),
	}
	s.blf = NewBLFManager(client, cfg.SIPRealm, func(extNum string) int64 {
		if ext, err := st.GetExtensionByNumber(extNum); err == nil && ext.LocationID != nil {
			return *ext.LocationID
		}
		return 0
	})
	dialogUA.ContactHDR.Address.Host = s.advertiseIP()

	s.registerHandlers()
	return s, nil
}

// Registrar returns the in-memory registration table.
func (s *Server) Registrar() *Registrar {
	return s.registrar
}

// Tracker returns the live agent state & wallboard tracker.
func (s *Server) Tracker() *AgentTracker {
	return s.tracker
}

// Wallboard returns a live snapshot of agent states, waiting calls, callbacks, and hotdesks.
func (s *Server) Wallboard() WallboardSnapshot {
	s.mu.RLock()
	hd := make(map[string]string, len(s.hotdesks))
	for k, v := range s.hotdesks {
		hd[k] = v
	}
	s.mu.RUnlock()
	return s.tracker.Snapshot(hd)
}

// ActiveCallsSnapshot returns currently active calls for the Admin UI.
func (s *Server) ActiveCallsSnapshot() []ActiveCallSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ActiveCallSummary, 0, len(s.activeCalls))
	for _, c := range s.activeCalls {
		out = append(out, ActiveCallSummary{
			ID:         c.ID,
			Direction:  c.Direction,
			FromNumber: c.FromNumber,
			ToNumber:   c.ToNumber,
			StartedAt:  c.StartedAt,
			Answered:   c.AnsweredAt != nil,
		})
	}
	return out
}

// ListenAndServe starts SIP listeners on UDP, TCP, and optional TLS.
func (s *Server) ListenAndServe(ctx context.Context) error {
	defer s.registrar.Close()
	go s.processQueueCallbacksLoop(ctx)
	errCh := make(chan error, 3)

	pnpShared := false
	if s.cfg.SIPUDPAddr != "" {
		laddr, err := net.ResolveUDPAddr("udp4", s.cfg.SIPUDPAddr)
		if err != nil {
			return fmt.Errorf("sip udp resolve %q: %w", s.cfg.SIPUDPAddr, err)
		}
		if laddr.Port == 5060 {
			pnpShared = true
		}
		go func() {
			log.Printf("sip: listening UDP on %s", s.cfg.SIPUDPAddr)
			udpConn, err := net.ListenUDP("udp4", laddr)
			if err != nil {
				errCh <- fmt.Errorf("sip udp: %w", err)
				return
			}
			go func() {
				<-ctx.Done()
				_ = udpConn.Close()
			}()
			var pktConn net.PacketConn = udpConn
			if pnpShared {
				joinPnPMulticast(udpConn)
				pktConn = &pnpPacketConn{
					PacketConn: udpConn,
					onPnP:      s.handleRawPnPPacket,
				}
			}
			if err := s.srv.ServeUDP(pktConn); err != nil && ctx.Err() == nil {
				errCh <- fmt.Errorf("sip udp: %w", err)
			}
		}()
	}
	if !pnpShared {
		go s.listenPnPMulticast(ctx)
	}
	if s.cfg.SIPTCPAddr != "" {
		go func() {
			log.Printf("sip: listening TCP on %s", s.cfg.SIPTCPAddr)
			if err := s.srv.ListenAndServe(ctx, "tcp", s.cfg.SIPTCPAddr); err != nil {
				errCh <- fmt.Errorf("sip tcp: %w", err)
			}
		}()
	}
	if s.cfg.SIPTLSAddr != "" {
		tlsCfg, err := s.loadOrGenerateTLS()
		if err != nil {
			log.Printf("sip: TLS disabled (%v)", err)
		} else {
			go func() {
				log.Printf("sip: listening TLS on %s", s.cfg.SIPTLSAddr)
				if err := s.srv.ListenAndServeTLS(ctx, "tcp", s.cfg.SIPTLSAddr, tlsCfg); err != nil {
					errCh <- fmt.Errorf("sip tls: %w", err)
				}
			}()
		}
	}

	select {
	case <-ctx.Done():
		_ = s.srv.Close()
		_ = s.ua.Close()
		return nil
	case err := <-errCh:
		return err
	}
}

func (s *Server) registerHandlers() {
	s.srv.OnOptions(func(req *sip.Request, tx sip.ServerTransaction) {
		res := sip.NewResponseFromRequest(req, 200, "OK", nil)
		res.AppendHeader(sip.NewHeader("Allow", "INVITE, ACK, CANCEL, BYE, OPTIONS, REGISTER, REFER, SUBSCRIBE, NOTIFY, UPDATE, PRACK"))
		res.AppendHeader(sip.NewHeader("Accept", "application/sdp"))
		res.AppendHeader(sip.NewHeader("Supported", "replaces, timer"))
		_ = tx.Respond(res)
	})

	s.srv.OnRegister(s.handleRegister)
	s.srv.OnInvite(s.handleInvite)
	s.srv.OnAck(s.handleAck)
	s.srv.OnBye(s.handleBye)
	s.srv.OnCancel(s.handleCancel)
	s.srv.OnRefer(s.handleRefer)
	s.srv.OnUpdate(s.handleUpdate)
	s.srv.OnPrack(s.handlePrack)
	s.srv.OnSubscribe(s.handleSubscribe)
}

// handleSubscribe routes SIP PnP (Event: ua-profile) or delegates BLF/MWI to BLFManager.
func (s *Server) handleSubscribe(req *sip.Request, tx sip.ServerTransaction) {
	if ev := req.GetHeader("Event"); ev != nil && strings.Contains(strings.ToLower(ev.Value()), "ua-profile") {
		s.handlePnPSubscribe(req, tx)
		return
	}
	s.blf.HandleSubscribe(req, tx)
}

func (s *Server) handlePnPSubscribe(req *sip.Request, tx sip.ServerTransaction) {
	toTag := uuid.NewString()[:8]
	res := sip.NewResponseFromRequest(req, 200, "OK", nil)
	res.AppendHeader(sip.NewHeader("Expires", "0"))
	if to := res.To(); to != nil {
		to.Params.Add("tag", toTag)
	}
	_ = tx.Respond(res)

	if s.client == nil {
		return
	}
	var targetURI sip.Uri
	if c := req.Contact(); c != nil {
		targetURI = c.Address
	} else if f := req.From(); f != nil {
		targetURI = f.Address
	}
	if src := resolveSourceAddr(req); src != "" {
		if h, pStr, err := net.SplitHostPort(src); err == nil {
			targetURI.Host = h
			if p, err := strconv.Atoi(pStr); err == nil {
				targetURI.Port = p
			}
		}
	}

	scheme := "http"
	host := s.advertiseIP()
	if s.cfg.ACMEDomain != "" {
		scheme = "https"
		host = s.cfg.ACMEDomain
	}
	httpAddr := s.cfg.HTTPAddr
	if httpAddr == "" {
		httpAddr = ":8080"
	}
	_, portStr, _ := net.SplitHostPort(httpAddr)
	if portStr == "" {
		portStr = "8080"
	}
	provURL := fmt.Sprintf("%s://%s:%s/prov/", scheme, host, portStr)

	notifyReq := sip.NewRequest(sip.NOTIFY, targetURI)
	if t := req.To(); t != nil {
		p := sip.NewParams()
		p.Add("tag", toTag)
		notifyReq.AppendHeader(&sip.FromHeader{Address: t.Address, Params: p})
	}
	if f := req.From(); f != nil {
		notifyReq.AppendHeader(&sip.ToHeader{Address: f.Address, Params: f.Params})
	}
	if cid := req.CallID(); cid != nil {
		c := sip.CallIDHeader(cid.Value())
		notifyReq.AppendHeader(&c)
	}
	notifyReq.AppendHeader(&sip.CSeqHeader{SeqNo: 1, MethodName: sip.NOTIFY})
	notifyReq.AppendHeader(sip.NewHeader("Event", "ua-profile"))
	notifyReq.AppendHeader(sip.NewHeader("Subscription-State", "terminated;reason=noresource"))
	notifyReq.AppendHeader(sip.NewHeader("Content-Type", "application/url"))
	notifyReq.SetBody([]byte(provURL))

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = s.client.Do(ctx, notifyReq)
	}()
}

// NotifyPhoneCheckSync sends a SIP NOTIFY (Event: check-sync) to all registered SIP endpoints
// for ext, triggering a remote re-provision or reboot.
func (s *Server) NotifyPhoneCheckSync(ext string, reboot bool) (int, error) {
	if s.client == nil {
		return 0, fmt.Errorf("sip client not initialized")
	}
	bindings := s.registrar.Lookup(ext)
	ev := "check-sync"
	if reboot {
		ev = "check-sync;reboot=true"
	}
	sent := 0
	for _, b := range bindings {
		if b.IsWebRTC || b.ContactURI == "" {
			continue
		}
		uri, err := parseTargetURI(b)
		if err != nil {
			continue
		}
		req := sip.NewRequest(sip.NOTIFY, uri)
		req.AppendHeader(sip.NewHeader("Event", ev))
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if _, err := s.client.Do(ctx, req); err == nil {
			sent++
		}
		cancel()
	}
	return sent, nil
}

func (s *Server) checkSIPSecurity(req *sip.Request, tx sip.ServerTransaction) (string, bool) {
	srcIP := sourceIP(req.Source())
	if s.limiter.IsBlocked(srcIP) {
		_ = tx.Respond(sip.NewResponseFromRequest(req, 403, "Rate Limited", nil))
		return srcIP, false
	}
	if ua := req.GetHeader("User-Agent"); ua != nil && security.IsKnownScannerUA(ua.Value()) {
		log.Printf("sip: blocked known scanner UA %q from %s", ua.Value(), srcIP)
		s.limiter.RecordFailure(srcIP)
		_ = tx.Respond(sip.NewResponseFromRequest(req, 403, "Forbidden", nil))
		return srcIP, false
	}
	if rules, err := s.store.ListIPRules(); err == nil && !security.IsSIPAllowed(srcIP, rules) {
		_ = tx.Respond(sip.NewResponseFromRequest(req, 403, "IP Blocked", nil))
		return srcIP, false
	}
	return srcIP, true
}

func (s *Server) handleRegister(req *sip.Request, tx sip.ServerTransaction) {
	srcIP, ok := s.checkSIPSecurity(req, tx)
	if !ok {
		return
	}

	from := req.From()
	if from == nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, 400, "Missing From", nil))
		return
	}
	extNum := from.Address.User
	ext, err := s.store.GetExtensionByNumber(extNum)
	if err != nil || !ext.Enabled {
		s.limiter.RecordFailure(srcIP)
		_ = tx.Respond(sip.NewResponseFromRequest(req, 403, "Forbidden", nil))
		return
	}

	authHdr := req.GetHeader("Authorization")
	if authHdr == nil {
		s.sendChallenge(req, tx, 401, "Unauthorized")
		return
	}
	user, ok := s.registrar.VerifyDigestRequest(authHdr.Value(), string(req.Method), req.Recipient.String(), s.currentConfig().SIPRealm, ext.SIPSecret)
	if !ok || ext.SIPAuthID() == "" || user != ext.SIPAuthID() {
		s.limiter.RecordFailure(srcIP)
		s.store.InsertEventLog("warn", "auth", fmt.Sprintf("SIP registration auth failed for %s from %s", extNum, srcIP))
		s.sendChallenge(req, tx, 401, "Unauthorized")
		return
	}

	const minRegisterExpires = 30
	const maxRegisterExpires = 3600
	expires := 300
	if expHdr := req.GetHeader("Expires"); expHdr != nil {
		if n, err := strconv.Atoi(strings.TrimSpace(expHdr.Value())); err == nil && n >= 0 {
			expires = n
		}
	}

	contactURI := ""
	if c := req.Contact(); c != nil {
		contactURI = c.Address.String()
		// RFC 3261 §10.3: Contact ;expires parameter takes precedence over Expires header.
		if c.Params != nil {
			if pExp, ok := c.Params.Get("expires"); ok {
				if n, err := strconv.Atoi(strings.TrimSpace(pExp)); err == nil && n >= 0 {
					expires = n
				}
			}
		}
	}
	if expires > 0 && expires < minRegisterExpires {
		res := sip.NewResponseFromRequest(req, 423, "Interval Too Brief", nil)
		res.AppendHeader(sip.NewHeader("Min-Expires", strconv.Itoa(minRegisterExpires)))
		_ = tx.Respond(res)
		return
	}
	if expires > maxRegisterExpires {
		expires = maxRegisterExpires
	}

	if expires == 0 {
		if contactURI == "" {
			contactURI = "*"
		}
		s.registrar.Unregister(ext.Number, contactURI)
		s.store.InsertEventLog("info", "sip", fmt.Sprintf("Unregistered SIP ext %s (%s)", ext.Number, srcIP))
	} else {
		uaStr := ""
		if uaHdr := req.GetHeader("User-Agent"); uaHdr != nil {
			uaStr = uaHdr.Value()
		}
		macHdrStr := ""
		if macHdr := req.GetHeader("MAC"); macHdr != nil {
			macHdrStr = macHdr.Value()
		}
		s.registrar.Register(ContactBinding{
			Extension:  ext.Number,
			ContactURI: contactURI,
			SourceAddr: resolveSourceAddr(req),
			Transport:  strings.ToLower(req.Transport()),
			UserAgent:  uaStr,
			MAC:        extractSIPMAC(macHdrStr, uaStr),
			ExpiresAt:  time.Now().Add(time.Duration(expires) * time.Second),
		}, ext.MaxContacts)
		s.store.InsertEventLog("info", "sip", fmt.Sprintf("Registered SIP ext %s (%s, %s)", ext.Number, strings.ToUpper(req.Transport()), srcIP))
	}

	res := sip.NewResponseFromRequest(req, 200, "OK", nil)
	res.AppendHeader(sip.NewHeader("Date", time.Now().UTC().Format("Mon, 02 Jan 2006 15:04:05 GMT")))
	res.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
	for _, b := range s.registrar.Lookup(ext.Number) {
		rem := int(time.Until(b.ExpiresAt).Seconds())
		if rem < 1 {
			rem = 1
		}
		res.AppendHeader(sip.NewHeader("Contact", fmt.Sprintf("<%s>;expires=%d", b.ContactURI, rem)))
	}
	_ = tx.Respond(res)
}

func (s *Server) sendChallenge(req *sip.Request, tx sip.ServerTransaction, code int, reason string) {
	nonce := s.registrar.IssueNonce()
	res := sip.NewResponseFromRequest(req, code, reason, nil)
	hdrName := "WWW-Authenticate"
	if code == 407 {
		hdrName = "Proxy-Authenticate"
	}
	val := fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=MD5, qop="auth"`, s.currentConfig().SIPRealm, nonce)
	res.AppendHeader(sip.NewHeader(hdrName, val))
	_ = tx.Respond(res)
}

func (s *Server) handleInvite(req *sip.Request, tx sip.ServerTransaction) {
	srcIP, ok := s.checkSIPSecurity(req, tx)
	if !ok {
		return
	}

	from := req.From()
	to := req.To()
	if from == nil || to == nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, 400, "Bad Request", nil))
		return
	}

	// RFC 3261 §14: In-dialog re-INVITE (To header has a tag).
	if to.Params != nil {
		if _, hasToTag := to.Params.Get("tag"); hasToTag {
			call, dlgID := s.lookupCallByRequest(req)
			if call == nil {
				_ = tx.Respond(sip.NewResponseFromRequest(req, 481, "Call/Transaction Does Not Exist", nil))
				return
			}
			s.handleReInvite(req, tx, call, dlgID)
			return
		}
	}

	fromNum := from.Address.User
	toNum := req.Recipient.User
	if toNum == "" {
		toNum = to.Address.User
	}

	// RFC 3325 / 3323: Extract P-Asserted-Identity & Privacy on inbound calls.
	privacyBlocked := false
	if privHdr := req.GetHeader("Privacy"); privHdr != nil {
		pVal := strings.ToLower(privHdr.Value())
		if strings.Contains(pVal, "id") || strings.Contains(pVal, "user") {
			privacyBlocked = true
		}
	}
	if strings.EqualFold(fromNum, "anonymous") || fromNum == "" {
		if pai := req.GetHeader("P-Asserted-Identity"); pai != nil {
			if u := extractSIPUser(pai.Value()); u != "" {
				fromNum = u
			}
		}
	}

	// RFC 4028 §6: Reject Session-Expires below Min-SE (90s) with 422 Session Interval Too Small.
	if minSE, tooSmall := checkSessionTimerTooSmall(req); tooSmall {
		res422 := sip.NewResponseFromRequest(req, 422, "Session Interval Too Small", nil)
		res422.AppendHeader(sip.NewHeader("Min-SE", strconv.Itoa(minSE)))
		_ = tx.Respond(res422)
		return
	}

	// Check if caller is an internal extension or an external trunk.
	direction := "internal"
	trunkName := ""
	callerExt, extErr := s.store.GetExtensionByNumber(fromNum)
	isTrunkCall := false
	if extErr != nil {
		if trunk := s.matchTrunkBySource(srcIP); trunk != nil {
			isTrunkCall = true
			direction = "inbound"
			trunkName = trunk.Name
			if reason, blocked := s.isCIDBlacklisted(fromNum); blocked {
				log.Printf("sip: blocked inbound CID %s (%s)", fromNum, reason)
				_ = tx.Respond(sip.NewResponseFromRequest(req, 603, "Decline", nil))
				_ = s.store.InsertCDR(store.CDR{
					CallID:      uuid.NewString(),
					Direction:   "inbound",
					FromNumber:  fromNum,
					ToNumber:    toNum,
					TrunkName:   trunkName,
					StartedAt:   time.Now().UTC(),
					Disposition: "blocked",
				})
				return
			}
		} else {
			s.limiter.RecordFailure(srcIP)
			_ = tx.Respond(sip.NewResponseFromRequest(req, 403, "Forbidden", nil))
			return
		}
	} else {
		if !callerExt.Enabled {
			_ = tx.Respond(sip.NewResponseFromRequest(req, 403, "Extension Disabled", nil))
			return
		}
		authHdr := req.GetHeader("Proxy-Authorization")
		if authHdr == nil {
			authHdr = req.GetHeader("Authorization")
		}
		if authHdr == nil {
			s.sendChallenge(req, tx, 407, "Proxy Authentication Required")
			return
		}
		user, ok := s.registrar.VerifyDigestRequest(authHdr.Value(), string(req.Method), req.Recipient.String(), s.currentConfig().SIPRealm, callerExt.SIPSecret)
		if !ok || callerExt.SIPAuthID() == "" || user != callerExt.SIPAuthID() {
			s.limiter.RecordFailure(srcIP)
			s.sendChallenge(req, tx, 407, "Proxy Authentication Required")
			return
		}
		// Hot-desking: attribute outbound calls, location, CID, and CDRs to the logged-in guest user.
		s.mu.RLock()
		guestExt := s.hotdesks[callerExt.Number]
		s.mu.RUnlock()
		if guestExt != "" {
			if gExt, gErr := s.store.GetExtensionByNumber(guestExt); gErr == nil && gExt.Enabled {
				fromNum = gExt.Number
				callerExt = gExt
			}
		}
	}

	// Accept Leg A into B2BUA DialogServerSession
	legA, err := s.dialogUA.ReadInvite(req, tx)
	if err != nil {
		log.Printf("sip: ReadInvite failed: %v", err)
		return
	}

	offerA, err := media.ParseSDPAudioOffer(req.Body())
	if err != nil {
		_ = legA.Respond(488, "Not Acceptable Here", nil)
		return
	}
	_ = legA.Respond(180, "Ringing", nil)
	legARemoteAddr := &net.UDPAddr{IP: net.ParseIP(offerA.IP), Port: offerA.Port}

	relay := media.NewRelaySession(s.pool)
	legALocalPort, err := relay.OpenSIPLegA(legARemoteAddr)
	if err != nil {
		relay.Close()
		_ = legA.Respond(500, "Media Allocation Failed", nil)
		return
	}
	legASDESInline := ""
	legASDESTag := ""
	if cTag, remoteKey, kErr := media.ParseSDESCryptoOffer(req.Body()); kErr == nil {
		if sdesKey, gErr := media.GenerateSDESKey(); gErr == nil {
			txCtx, _ := media.NewSRTPContext(sdesKey.RawKeySalt)
			rxCtx, _ := media.NewSRTPContext(remoteKey)
			if txCtx != nil && rxCtx != nil {
				relay.SetLegASRTP(txCtx, rxCtx)
				legASDESInline = sdesKey.InlineB64
				legASDESTag = cTag
			}
		}
	}

	callCtx, cancel := context.WithCancel(context.Background())
	var locID int64
	var locName string
	if !isTrunkCall && callerExt != nil && callerExt.LocationID != nil {
		locID = *callerExt.LocationID
		locName = callerExt.LocationName
	}
	call := &ActiveCall{
		ID:             uuid.NewString(),
		Direction:      direction,
		FromNumber:     fromNum,
		ToNumber:       toNum,
		TrunkName:      trunkName,
		LocationID:     locID,
		LocationName:   locName,
		StartedAt:      time.Now().UTC(),
		Relay:          relay,
		LegAServer:     legA,
		LegASDESInline: legASDESInline,
		LegASDESTag:    legASDESTag,
		LegAOffer:      &offerA,
		PrivacyBlocked: privacyBlocked,
		CancelFunc:     cancel,
	}

	s.trackCall(call, legA.ID)

	// RFC 3891 §3: Standalone INVITE with Replaces header replaces an existing dialog.
	if repHdr := req.GetHeader("Replaces"); repHdr != nil {
		repCallID, repToTag, repFromTag := parseReplacesValue(repHdr.Value())
		replaced := s.findReplacedCall(call.ID, repCallID, repToTag, repFromTag)
		if replaced == nil || replaced.Relay == nil {
			s.endCall(call, "failed")
			_ = legA.Respond(481, "Call/Transaction Does Not Exist", nil)
			return
		}
		sdpA := s.buildLegASDP(call, legALocalPort)
		if err := s.respondLegASDP(call, sdpA); err != nil {
			s.endCall(call, "failed")
			return
		}
		call.Relay.SetLegAPacketHook(func(pkt []byte) {
			replaced.Relay.SendToLegB(pkt)
		})
		replaced.Relay.SetLegBPacketHook(func(pkt []byte) {
			call.Relay.SendToLegA(pkt)
		})
		if replaced.LegAServer != nil {
			go func() {
				_ = replaced.LegAServer.Bye(context.Background())
			}()
		}
		return
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		if isTrunkCall {
			call.DIDCalled = toNum
			var routeLocID int64
			fromNum, toNum, routeLocID = s.applyInboundCIDAndDID(fromNum, toNum, call.TrunkName)
			call.FromNumber = fromNum
			call.ToNumber = toNum
			if routeLocID > 0 {
				call.LocationID = routeLocID
				if loc, lErr := s.store.GetLocationByID(routeLocID); lErr == nil {
					call.LocationName = loc.Name
				}
			}
		}

		var err error
		if isTrunkCall && call.DIDCalled != "" {
			if loc, lErr := s.store.GetLocationByDID(call.DIDCalled); lErr == nil && loc != nil {
				err = s.executeLocationRoute(callCtx, call, fromNum, loc, legALocalPort)
			} else {
				err = s.connectLegB(callCtx, call, fromNum, toNum, legALocalPort)
			}
		} else {
			err = s.connectLegB(callCtx, call, fromNum, toNum, legALocalPort)
		}
		if err != nil {
			log.Printf("call %s (%s -> %s) failed: %v", call.ID, fromNum, toNum, err)
			s.store.InsertEventLog("warn", "call", fmt.Sprintf("Call failed (%s -> %s): %v", fromNum, toNum, err))
			_ = legA.Respond(486, "Busy / Unavailable", nil)
			s.endCall(call, "missed")
		}
	}()

	select {
	case <-done:
	case <-tx.Done():
		cancel()
		<-done
	}
}

func (s *Server) connectLegB(ctx context.Context, call *ActiveCall, fromNum, toNum string, legALocalPort int) error {
	// 0. Check feature dial codes (*97 voicemail, *70x park retrieve).
	if strings.HasPrefix(toNum, "*") {
		if handled, err := s.handleDialCode(ctx, call, fromNum, toNum, legALocalPort); handled {
			return err
		}
	}

	// 1. Check if destination is an internal extension (SIP + WebRTC forking).
	if destExt, err := s.store.GetExtensionByNumber(toNum); err == nil && destExt.Enabled {
		return s.routeToExtension(ctx, call, fromNum, destExt, legALocalPort)
	}

	// 2. Check Ring Groups, IVRs, and Call Queues.
	if rg, err := s.store.GetRingGroupByNumber(toNum); err == nil {
		return s.executeRingGroup(ctx, call, fromNum, rg, legALocalPort)
	}
	if ivr, err := s.store.GetIVRByNumber(toNum); err == nil {
		return s.executeIVR(ctx, call, fromNum, ivr, legALocalPort)
	}
	if q, err := s.store.GetCallQueueByNumber(toNum); err == nil {
		return s.executeCallQueue(ctx, call, fromNum, q, legALocalPort)
	}
	if conf, err := s.store.GetConferenceRoomByNumber(toNum); err == nil {
		return s.joinPINProtectedConference(ctx, call, conf, legALocalPort)
	}

	// 2. Otherwise check outbound routes (e.g., Twilio trunk).
	routes, err := s.store.ListOutboundRoutes()
	if err == nil {
		trunks, _ := s.store.ListTrunks()
		trunkByID := make(map[int64]store.Trunk)
		for _, t := range trunks {
			trunkByID[t.ID] = t
		}
		for _, r := range routes {
			if !r.Enabled || !matchPattern(r.Pattern, toNum) {
				continue
			}
			if r.NumberLength > 0 && len(toNum) != r.NumberLength {
				continue
			}
			if r.FromExtensions != "" && !csvContains(r.FromExtensions, fromNum) {
				continue
			}
			trunk, ok := trunkByID[r.TrunkID]
			pinnedByDID := false
			// Resolve active outbound DID for this extension and pin to the DID's trunk if configured.
			selectedDID := strings.TrimSpace(call.FromDID)
			allowedDIDs, _ := s.store.ListDIDsForExtension(fromNum)
			if selectedDID != "" {
				allowed := false
				for _, d := range allowedDIDs {
					if strings.TrimPrefix(d.Number, "+") == strings.TrimPrefix(selectedDID, "+") {
						selectedDID = d.Number
						allowed = true
						break
					}
				}
				if !allowed {
					return fmt.Errorf("outbound DID %s is not assigned to extension %s", selectedDID, fromNum)
				}
			} else if len(allowedDIDs) > 0 {
				selectedDID = allowedDIDs[0].Number
			}
			if selectedDID != "" {
				call.FromDID = selectedDID
				if didRec, dErr := s.store.GetDIDByNumber(selectedDID); dErr == nil && didRec != nil && didRec.TrunkID != nil && *didRec.TrunkID > 0 {
					if dt, dok := trunkByID[*didRec.TrunkID]; dok {
						trunk = dt
						ok = true
						pinnedByDID = true
					}
				}
			}
			if !ok || !trunk.Enabled {
				continue
			}
			dialNum := toNum
			if r.StripDigits > 0 && len(dialNum) > r.StripDigits {
				dialNum = dialNum[r.StripDigits:]
			}
			dialNum = r.Prepend + dialNum
			normalized := dialplan.NormalizeE164(dialNum, s.cfg.DefaultCountryCode, false)
			if err := s.checkOutboundCountryAllowed(normalized); err != nil {
				return err
			}
			call.Direction = "outbound"
			call.TrunkName = trunk.Name
			if fromExt, extErr := s.store.GetExtensionByNumber(fromNum); extErr == nil && shouldEnforceRecording(fromExt, call) {
				s.ensureRecording(call, true)
			}
			err := s.dialSIPTrunk(ctx, call, fromNum, normalized, trunk, legALocalPort)
			if err != nil && !pinnedByDID && r.FailoverTrunkID != nil && *r.FailoverTrunkID > 0 {
				if fbTrunk, ok := trunkByID[*r.FailoverTrunkID]; ok && fbTrunk.Enabled {
					call.TrunkName = fbTrunk.Name
					return s.dialSIPTrunk(ctx, call, fromNum, normalized, fbTrunk, legALocalPort)
				}
			}
			return err
		}
	}

	return fmt.Errorf("no route to destination %s", toNum)
}

func (s *Server) ringExtension(ctx context.Context, call *ActiveCall, fromNum, targetExt string, legALocalPort int) error {
	return s.ringExtensionWithHeaders(ctx, call, fromNum, targetExt, legALocalPort)
}

func (s *Server) ringExtensionWithHeaders(ctx context.Context, call *ActiveCall, fromNum, targetExt string, legALocalPort int, extraHeaders ...sip.Header) error {
	// Resolve hot-desking: if targetExt is logged into a host desk phone, ring the host phone's contacts.
	dialExt := targetExt
	s.mu.RLock()
	for hostExt, userExt := range s.hotdesks {
		if userExt == targetExt {
			dialExt = hostExt
			break
		}
	}
	s.mu.RUnlock()

	bindings := s.registrar.Lookup(dialExt)
	hasWebRTC := s.hub != nil && s.hub.IsConnected(targetExt)

	if len(bindings) == 0 && !hasWebRTC {
		return fmt.Errorf("extension %s has no active registrations", targetExt)
	}

	forkCtx, forkCancel := context.WithTimeout(ctx, 45*time.Second)
	defer forkCancel()

	if s.blf != nil {
		s.blf.PublishState(targetExt, BLFRinging)
		s.blf.PublishState(fromNum, BLFBusy)
	}

	type legResult struct {
		err        error
		clientSess *sipgo.DialogClientSession
		isWebRTC   bool
	}
	resCh := make(chan legResult, len(bindings)+1)

	displayFrom := fromNum
	if call != nil && strings.TrimSpace(call.CallerDisplayPrefix) != "" {
		displayFrom = fmt.Sprintf("[%s] %s", strings.TrimSpace(call.CallerDisplayPrefix), fromNum)
	}

	if hasWebRTC {
		go func() {
			err := s.hub.OfferIncomingCall(forkCtx, targetExt, call.ID, displayFrom, call.Relay)
			resCh <- legResult{err: err, isWebRTC: true}
		}()
	}

	for _, b := range bindings {
		if b.IsWebRTC {
			continue
		}
		binding := b
		go func() {
			legBPort, err := call.Relay.OpenSIPLegB(nil)
			if err != nil {
				resCh <- legResult{err: err}
				return
			}
			sdp := media.BuildSDPAudioWithCodecs(s.advertiseIP(), legBPort, time.Now().Unix(), s.currentConfig().Codecs)
			recipient, err := parseTargetURI(binding)
			if err != nil {
				resCh <- legResult{err: err}
				return
			}
			fromHdr := newFromHeader(displayFrom, fromNum, s.advertiseIP())
			hdrs := append([]sip.Header{fromHdr}, extraHeaders...)
			sess, err := s.dialogUA.Invite(forkCtx, recipient, sdp, hdrs...)
			if err != nil {
				resCh <- legResult{err: err}
				return
			}
			err = sess.WaitAnswer(forkCtx, sipgo.AnswerOptions{})
			if err != nil {
				_ = sess.Close()
				resCh <- legResult{err: err}
				return
			}
			if ip, port, parseErr := media.ParseSDPAudio(sess.InviteResponse.Body()); parseErr == nil {
				call.Relay.SetLegBRemote(&net.UDPAddr{IP: net.ParseIP(ip), Port: port})
			}
			_ = sess.Ack(context.Background())
			resCh <- legResult{clientSess: sess}
		}()
	}

	attempts := len(bindings)
	if hasWebRTC {
		attempts++
	}
	for i := 0; i < attempts; i++ {
		res := <-resCh
		if res.err != nil {
			continue
		}
		// First leg to answer wins; cancel other forked branches.
		forkCancel()
		now := time.Now().UTC()
		call.AnsweredAt = &now
		call.AnsweredBy = targetExt
		if s.currentConfig().RecordCalls {
			if destExt, extErr := s.store.GetExtensionByNumber(targetExt); extErr == nil && shouldEnforceRecording(destExt, call) {
				s.ensureRecording(call, true)
			}
		}
		if s.blf != nil {
			s.blf.PublishState(targetExt, BLFBusy)
		}

		if res.isWebRTC {
			call.LegBWebRTC = targetExt
		} else if res.clientSess != nil {
			call.LegBClient = res.clientSess
			s.mu.Lock()
			s.dialogToCall[res.clientSess.ID] = call
			s.mu.Unlock()
		}

		if call.LegAServer != nil {
			sdpA := s.buildLegASDP(call, legALocalPort)
			if err := s.respondLegASDP(call, sdpA); err != nil {
				return err
			}
		}
		return nil
	}

	return fmt.Errorf("all endpoints for %s failed or timed out", targetExt)
}

func (s *Server) dialSIPTrunk(ctx context.Context, call *ActiveCall, fromNum, dialNum string, trunk store.Trunk, legALocalPort int) error {
	legBPort, err := call.Relay.OpenSIPLegB(nil)
	if err != nil {
		return err
	}
	codecs := s.currentConfig().Codecs
	if trunk.Codecs != "" {
		codecs = strings.Split(trunk.Codecs, ",")
	}
	var sdesKey media.SDESKey
	useSRTP := trunk.SecureRTP || strings.EqualFold(trunk.Transport, "tls")
	var sdp []byte
	if useSRTP {
		call.Relay.SetLegBExpectsSRTP(true)
		sdesKey, err = media.GenerateSDESKey()
		if err != nil {
			return err
		}
		sdp = media.BuildSDESAudioSDP(s.advertiseIP(), legBPort, time.Now().Unix(), codecs, sdesKey.InlineB64)
	} else {
		sdp = media.BuildSDPAudioWithCodecs(s.advertiseIP(), legBPort, time.Now().Unix(), codecs)
	}

	domain := trunk.FromDomain
	if domain == "" {
		domain = trunk.Host
	}
	targetHost, targetPort := resolveSIPTarget(trunk.Host, trunk.Port, trunk.Transport)
	recipient := sip.Uri{
		User: dialNum,
		Host: targetHost,
		Port: targetPort,
	}
	if trunk.Transport == "tcp" || trunk.Transport == "tls" {
		recipient.UriParams = sip.NewParams()
		recipient.UriParams.Add("transport", trunk.Transport)
	}

	cidUser := call.FromDID
	cidName := ""
	var locIDForEmergency int64
	if call.LocationID > 0 {
		locIDForEmergency = call.LocationID
	}
	if ext, err := s.store.GetExtensionByNumber(fromNum); err == nil {
		if ext.LocationID != nil && locIDForEmergency == 0 {
			locIDForEmergency = *ext.LocationID
		}
		if cidUser == "" {
			if ext.OutboundCID != "" {
				cidUser = ext.OutboundCID
			} else if ext.AssignedDID != "" {
				cidUser = ext.AssignedDID
			} else if ext.LocationID != nil {
				if loc, lErr := s.store.GetLocationByID(*ext.LocationID); lErr == nil && loc.DefaultCallerID != "" {
					cidUser = loc.DefaultCallerID
				}
			}
		}
		if ext.CallerID != "" {
			cidName = ext.CallerID
		}
	}
	if isEmergencyNumber(dialNum) {
		var locName string
		if locIDForEmergency > 0 {
			if loc, lErr := s.store.GetLocationByID(locIDForEmergency); lErr == nil {
				locName = loc.Name
				if loc.EmergencyCID != "" {
					cidUser = loc.EmergencyCID
				}
			}
		}
		s.notifyEmergencyCall(fromNum, dialNum, locName, cidUser)
	}
	if cidUser == "" {
		cidUser = trunk.DefaultCID
	}
	if cidUser == "" {
		return fmt.Errorf("no outbound caller ID configured for extension %s, location, or trunk %s", fromNum, trunk.Name)
	}
	if cidName == "" {
		cidName = cidUser
	}

	fromHdr := newFromHeader(cidName, cidUser, domain)
	paiHdr := sip.NewHeader("P-Asserted-Identity", fmt.Sprintf("<sip:%s@%s>", cidUser, domain))
	var inviteHeaders []sip.Header
	if call.PrivacyBlocked && !isEmergencyNumber(dialNum) {
		fromHdr = newFromHeader("Anonymous", "anonymous", "anonymous.invalid")
		inviteHeaders = append(inviteHeaders, fromHdr, paiHdr, sip.NewHeader("Privacy", "id"))
	} else {
		inviteHeaders = append(inviteHeaders, fromHdr, paiHdr)
	}
	log.Printf("sip: outbound trunk invite call=%s from=%s cid=%s to=%s host=%s:%d transport=%s",
		call.ID, fromNum, cidUser, dialNum, trunk.Host, trunk.Port, trunk.Transport)
	sess, err := s.dialogUA.Invite(ctx, recipient, sdp, inviteHeaders...)
	if err != nil {
		s.store.InsertEventLog("error", "trunk", fmt.Sprintf("Trunk %s invite failed (%s -> %s): %v", trunk.Name, cidUser, dialNum, err))
		return err
	}
	err = sess.WaitAnswer(ctx, sipgo.AnswerOptions{
		Username: trunk.Username,
		Password: trunk.Password,
		OnResponse: func(res *sip.Response) error {
			if res.StatusCode == 183 && len(res.Body()) > 0 {
				if ip, port, parseErr := media.ParseSDPAudio(res.Body()); parseErr == nil {
					call.Relay.SetLegBRemote(&net.UDPAddr{IP: net.ParseIP(ip), Port: port})
				}
				if useSRTP {
					if remoteKey, kErr := media.ParseSDESCryptoFromSDP(res.Body()); kErr == nil {
						txCtx, _ := media.NewSRTPContext(sdesKey.RawKeySalt)
						rxCtx, _ := media.NewSRTPContext(remoteKey)
						if txCtx != nil && rxCtx != nil {
							call.Relay.SetLegBSRTP(txCtx, rxCtx)
						}
					}
				}
				if call.LegAServer != nil && legALocalPort > 0 {
					sdpA := s.buildLegASDP(call, legALocalPort)
					res183 := sip.NewResponseFromRequest(call.LegAServer.InviteRequest, 183, "Session Progress", sdpA)
					res183.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
					_ = call.LegAServer.WriteResponse(res183)
				}
			}
			return nil
		},
	})
	if err != nil {
		s.store.InsertEventLog("warn", "trunk", fmt.Sprintf("Trunk %s call failed (%s -> %s): %v", trunk.Name, cidUser, dialNum, err))
		_ = sess.Close()
		return err
	}
	if ip, port, parseErr := media.ParseSDPAudio(sess.InviteResponse.Body()); parseErr == nil {
		call.Relay.SetLegBRemote(&net.UDPAddr{IP: net.ParseIP(ip), Port: port})
	}
	if useSRTP {
		if remoteKey, kErr := media.ParseSDESCryptoFromSDP(sess.InviteResponse.Body()); kErr == nil {
			txCtx, _ := media.NewSRTPContext(sdesKey.RawKeySalt)
			rxCtx, _ := media.NewSRTPContext(remoteKey)
			if txCtx != nil && rxCtx != nil {
				call.Relay.SetLegBSRTP(txCtx, rxCtx)
			}
		}
	}
	_ = sess.Ack(context.Background())

	now := time.Now().UTC()
	call.AnsweredAt = &now
	call.AnsweredBy = dialNum
	call.LegBClient = sess
	s.mu.Lock()
	s.dialogToCall[sess.ID] = call
	s.mu.Unlock()

	if call.LegAServer != nil {
		sdpA := s.buildLegASDP(call, legALocalPort)
		return s.respondLegASDP(call, sdpA)
	}
	return nil
}

// DialFromWebRTC implements webrtc.CallRouter for browser-originated calls.
func (s *Server) DialFromWebRTC(ctx context.Context, fromExt, target, fromDID string, relay *media.RelaySession, onHangup func()) (string, error) {
	callCtx, cancel := context.WithCancel(ctx)
	call := &ActiveCall{
		ID:          uuid.NewString(),
		Direction:   "internal",
		FromNumber:  fromExt,
		ToNumber:    target,
		FromDID:     fromDID,
		StartedAt:   time.Now().UTC(),
		Relay:       relay,
		LegAWebRTC:  fromExt,
		OnEndWebRTC: onHangup,
		CancelFunc:  cancel,
	}
	s.trackCall(call, "")

	go func() {
		if err := s.connectLegB(callCtx, call, fromExt, target, 0); err != nil {
			log.Printf("webrtc call %s failed: %v", call.ID, err)
			s.store.InsertEventLog("warn", "call", fmt.Sprintf("WebRTC call failed (%s -> %s): %v", fromExt, target, err))
			s.endCall(call, "missed")
			return
		}
		if call.LegAWebRTC != "" && s.hub != nil {
			s.hub.NotifyConnected(call.LegAWebRTC, call.ID)
		}
	}()
	return call.ID, nil
}

// HangupCall implements webrtc.CallRouter to tear down a call by ID.
func (s *Server) HangupCall(callID string) {
	s.mu.RLock()
	call, ok := s.activeCalls[callID]
	s.mu.RUnlock()
	if ok {
		call.mu.Lock()
		if call.HangupBy == "" {
			if call.LegBWebRTC != "" {
				call.HangupBy = "callee"
			} else if call.LegAWebRTC != "" {
				call.HangupBy = "caller"
			}
		}
		call.mu.Unlock()
		s.endCall(call, "answered")
	}
}

// ToggleCallRecording starts or stops on-demand call recording for an active call.
func (s *Server) ToggleCallRecording(callID string, start bool) (active bool, locked bool, err error) {
	cfg := s.currentConfig()
	s3Client := s.currentS3()
	if !cfg.RecordCalls || s3Client == nil || !s3Client.Enabled() {
		return false, false, fmt.Errorf("call recording requires system recording and S3 storage to be enabled")
	}
	s.mu.RLock()
	call, ok := s.activeCalls[callID]
	s.mu.RUnlock()
	if !ok {
		return false, false, fmt.Errorf("active call not found")
	}
	call.mu.Lock()
	defer call.mu.Unlock()
	if call.RecordingLocked {
		return call.RecordingActive, true, nil
	}
	if call.Relay == nil {
		return false, false, fmt.Errorf("media relay unavailable")
	}
	if start {
		if call.Recorder == nil {
			call.Recorder = media.NewCallRecorder()
		}
		call.Relay.SetLegAPacketHook(call.Recorder.PushLegA)
		call.Relay.SetLegBPacketHook(call.Recorder.PushLegB)
		call.RecordingActive = true
	} else {
		call.Relay.SetLegAPacketHook(nil)
		call.Relay.SetLegBPacketHook(nil)
		call.RecordingActive = false
	}
	return call.RecordingActive, false, nil
}

// GetCallRecordingState returns whether system recording is enabled and the call's current recording state.
func (s *Server) GetCallRecordingState(callID string) (enabled bool, active bool, locked bool) {
	cfg := s.currentConfig()
	s3Client := s.currentS3()
	if !cfg.RecordCalls || s3Client == nil || !s3Client.Enabled() {
		return false, false, false
	}
	s.mu.RLock()
	call, ok := s.activeCalls[callID]
	s.mu.RUnlock()
	if !ok {
		return true, false, false
	}
	call.mu.Lock()
	defer call.mu.Unlock()
	return true, call.RecordingActive, call.RecordingLocked
}

// RegisterWebRTC implements webrtc.CallRouter to mirror WebRTC presence in the Registrar.
func (s *Server) RegisterWebRTC(ext string, isConnected bool) {
	if isConnected {
		s.registrar.Register(ContactBinding{
			Extension:  ext,
			ContactURI: "webrtc:" + ext,
			SourceAddr: "websocket",
			Transport:  "wss",
			UserAgent:  "Sideband WebRTC Softphone",
			IsWebRTC:   true,
			ExpiresAt:  time.Now().Add(24 * time.Hour),
		}, 10)
		s.store.InsertEventLog("info", "webrtc", fmt.Sprintf("WebRTC softphone connected for ext %s", ext))
	} else {
		s.registrar.Unregister(ext, "webrtc:"+ext)
		s.store.InsertEventLog("info", "webrtc", fmt.Sprintf("WebRTC softphone disconnected for ext %s", ext))
	}
}

func (s *Server) lookupCallByRequest(req *sip.Request) (*ActiveCall, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if id, err := sip.DialogIDFromRequestUAS(req); err == nil {
		if call := s.dialogToCall[id]; call != nil {
			return call, id
		}
	}
	if id, err := sip.DialogIDFromRequestUAC(req); err == nil {
		if call := s.dialogToCall[id]; call != nil {
			return call, id
		}
	}
	return nil, ""
}

func (s *Server) handleAck(req *sip.Request, tx sip.ServerTransaction) {
	call, _ := s.lookupCallByRequest(req)
	if call != nil && call.LegAServer != nil {
		_ = call.LegAServer.ReadAck(req, tx)
	}
}

func (s *Server) handleBye(req *sip.Request, tx sip.ServerTransaction) {
	call, dialogID := s.lookupCallByRequest(req)
	if call == nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, 481, "Call/Transaction Does Not Exist", nil))
		return
	}

	if call.LegAServer != nil && call.LegAServer.ID == dialogID {
		call.mu.Lock()
		if call.HangupBy == "" {
			call.HangupBy = "caller"
		}
		call.mu.Unlock()
		_ = call.LegAServer.ReadBye(req, tx)
	} else if call.LegBClient != nil && call.LegBClient.ID == dialogID {
		call.mu.Lock()
		if call.HangupBy == "" {
			call.HangupBy = "callee"
		}
		call.mu.Unlock()
		_ = call.LegBClient.ReadBye(req, tx)
	}
	s.endCall(call, "answered")
}

func (s *Server) handleCancel(req *sip.Request, tx sip.ServerTransaction) {
	_ = tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil))
	call, _ := s.lookupCallByRequest(req)
	if call != nil {
		s.endCall(call, "missed")
	}
}

// handleReInvite processes an RFC 3261 §14 in-dialog re-INVITE (hold/resume, codec/port update, T.38).
func (s *Server) handleReInvite(req *sip.Request, tx sip.ServerTransaction, call *ActiveCall, dlgID string) {
	if minSE, tooSmall := checkSessionTimerTooSmall(req); tooSmall {
		res422 := sip.NewResponseFromRequest(req, 422, "Session Interval Too Small", nil)
		res422.AppendHeader(sip.NewHeader("Min-SE", strconv.Itoa(minSE)))
		_ = tx.Respond(res422)
		return
	}
	isLegA := call.LegAServer != nil && call.LegAServer.ID == dlgID
	var ansSDP []byte
	if len(req.Body()) > 0 {
		offer, err := media.ParseSDPAudioOffer(req.Body())
		if err != nil {
			_ = tx.Respond(sip.NewResponseFromRequest(req, 488, "Not Acceptable Here", nil))
			return
		}
		if call.Relay != nil {
			if offer.IsT38 {
				call.Relay.SetT38Mode(true)
			}
			s.updateHoldMOH(call, isLegA, &offer)
			remoteAddr := &net.UDPAddr{IP: net.ParseIP(offer.IP), Port: offer.Port}
			if isLegA {
				call.Relay.SetLegARemote(remoteAddr)
				call.LegAOffer = &offer
				ansSDP = s.buildLegASDP(call, call.Relay.LegAPort())
			} else {
				call.Relay.SetLegBRemote(remoteAddr)
				ansSDP = media.BuildSDPAudioAnswer(s.advertiseIP(), call.Relay.LegBPort(), time.Now().Unix(), s.cfg.Codecs, &offer)
			}
		}
	} else if call.Relay != nil {
		if isLegA {
			ansSDP = s.buildLegASDP(call, call.Relay.LegAPort())
		} else {
			ansSDP = media.BuildSDPAudioAnswer(s.advertiseIP(), call.Relay.LegBPort(), time.Now().Unix(), s.cfg.Codecs, nil)
		}
	}
	res := sip.NewResponseFromRequest(req, 200, "OK", ansSDP)
	if len(ansSDP) > 0 {
		res.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	}
	s.applySessionTimerHeaders(req, res)
	_ = tx.Respond(res)
}

func (s *Server) updateHoldMOH(call *ActiveCall, isLegA bool, offer *media.SDPMediaOffer) {
	if call == nil || call.Relay == nil || offer == nil || offer.IsT38 {
		return
	}
	call.mu.Lock()
	if call.holdMOHCancel != nil {
		call.holdMOHCancel()
		call.holdMOHCancel = nil
	}
	if offer.Direction == "sendonly" || offer.Direction == "inactive" {
		mohCtx, mohCancel := context.WithCancel(context.Background())
		call.holdMOHCancel = mohCancel
		call.mu.Unlock()
		moh := s.resolveGreetingOrTone(nil, "", "hold_moh", "", "", 392.0, 800)
		go call.Relay.PlayPCMUOnLeg(mohCtx, moh, true, !isLegA)
		return
	}
	call.mu.Unlock()
}

// handleUpdate processes an RFC 3311 in-dialog UPDATE request.
func (s *Server) handleUpdate(req *sip.Request, tx sip.ServerTransaction) {
	if minSE, tooSmall := checkSessionTimerTooSmall(req); tooSmall {
		res422 := sip.NewResponseFromRequest(req, 422, "Session Interval Too Small", nil)
		res422.AppendHeader(sip.NewHeader("Min-SE", strconv.Itoa(minSE)))
		_ = tx.Respond(res422)
		return
	}
	call, dlgID := s.lookupCallByRequest(req)
	if call == nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, 481, "Call/Transaction Does Not Exist", nil))
		return
	}
	isLegA := call.LegAServer != nil && call.LegAServer.ID == dlgID
	var ansSDP []byte
	if len(req.Body()) > 0 {
		offer, err := media.ParseSDPAudioOffer(req.Body())
		if err != nil {
			_ = tx.Respond(sip.NewResponseFromRequest(req, 488, "Not Acceptable Here", nil))
			return
		}
		if call.Relay != nil {
			if offer.IsT38 {
				call.Relay.SetT38Mode(true)
			}
			s.updateHoldMOH(call, isLegA, &offer)
			remoteAddr := &net.UDPAddr{IP: net.ParseIP(offer.IP), Port: offer.Port}
			if isLegA {
				call.Relay.SetLegARemote(remoteAddr)
				call.LegAOffer = &offer
				ansSDP = s.buildLegASDP(call, call.Relay.LegAPort())
			} else {
				call.Relay.SetLegBRemote(remoteAddr)
				ansSDP = media.BuildSDPAudioAnswer(s.advertiseIP(), call.Relay.LegBPort(), time.Now().Unix(), s.cfg.Codecs, &offer)
			}
		}
	}
	res := sip.NewResponseFromRequest(req, 200, "OK", ansSDP)
	if len(ansSDP) > 0 {
		res.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	}
	s.applySessionTimerHeaders(req, res)
	_ = tx.Respond(res)
}

// handlePrack processes an RFC 3262 PRACK request for reliable provisional responses.
func (s *Server) handlePrack(req *sip.Request, tx sip.ServerTransaction) {
	call, _ := s.lookupCallByRequest(req)
	if call == nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, 481, "Call/Transaction Does Not Exist", nil))
		return
	}
	_ = tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil))
}

// checkSessionTimerTooSmall enforces RFC 4028 §6 minimum session interval (90s / Min-SE).
func checkSessionTimerTooSmall(req *sip.Request) (int, bool) {
	seHdr := req.GetHeader("Session-Expires")
	if seHdr == nil {
		return 0, false
	}
	minSE := 90
	if mHdr := req.GetHeader("Min-SE"); mHdr != nil {
		if n, err := strconv.Atoi(strings.TrimSpace(mHdr.Value())); err == nil && n > minSE {
			minSE = n
		}
	}
	val := strings.TrimSpace(seHdr.Value())
	if semi := strings.IndexByte(val, ';'); semi >= 0 {
		val = strings.TrimSpace(val[:semi])
	}
	if seSecs, err := strconv.Atoi(val); err == nil && seSecs > 0 && seSecs < minSE {
		return minSE, true
	}
	return minSE, false
}

// applySessionTimerHeaders negotiates RFC 4028 Session-Expires on 200 OK responses.
func (s *Server) applySessionTimerHeaders(req *sip.Request, res *sip.Response) {
	seHdr := req.GetHeader("Session-Expires")
	if seHdr == nil {
		return
	}
	val := strings.TrimSpace(seHdr.Value())
	seSecs := 1800
	if semi := strings.IndexByte(val, ';'); semi >= 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(val[:semi])); err == nil && n > 0 {
			seSecs = n
		}
	} else if n, err := strconv.Atoi(val); err == nil && n > 0 {
		seSecs = n
	}
	if seSecs < 90 {
		seSecs = 90
	}
	res.AppendHeader(sip.NewHeader("Supported", "timer"))
	res.AppendHeader(sip.NewHeader("Require", "timer"))
	res.AppendHeader(sip.NewHeader("Session-Expires", fmt.Sprintf("%d;refresher=uas", seSecs)))
}

func isEmergencyNumber(num string) bool {
	n := strings.TrimSpace(num)
	switch n {
	case "911", "1911", "+1911", "933", "112", "999", "000":
		return true
	}
	return false
}

func (s *Server) notifyEmergencyCall(fromNum, dialNum, locName, emergencyCID string) {
	msg := fmt.Sprintf("EMERGENCY CALL ALERT: Extension %s dialed %s (Location: %s, Emergency CID: %s)", fromNum, dialNum, locName, emergencyCID)
	log.Printf("sip: %s", msg)
	s.store.InsertEventLog("warn", "emergency", msg)
	cfg := s.currentConfig()
	smtpCfg := notify.SMTPConfig{
		Host: cfg.SMTPHost,
		Port: cfg.SMTPPort,
		User: cfg.SMTPUser,
		Pass: cfg.SMTPPass,
		From: cfg.SMTPFrom,
	}
	if !smtpCfg.Enabled() {
		return
	}
	go func() {
		exts, err := s.store.ListExtensions()
		if err != nil {
			return
		}
		subj := fmt.Sprintf("[ALERT] Emergency %s dialed by Ext %s", dialNum, fromNum)
		body := fmt.Sprintf("Emergency call placed at %s\nExtension: %s\nDialed: %s\nLocation: %s\nCaller ID: %s\n",
			time.Now().UTC().Format(time.RFC1123), fromNum, dialNum, locName, emergencyCID)
		for _, e := range exts {
			if !e.Enabled || strings.TrimSpace(e.Email) == "" {
				continue
			}
			switch e.Role {
			case "system_owner", "system_admin", "location_admin", "receptionist":
				_ = notify.SendVoicemailEmail(smtpCfg, e.Email, subj, body, "")
			}
		}
	}()
}

func extractSIPUser(hdrVal string) string {
	start := strings.Index(hdrVal, "sip:")
	if start < 0 {
		start = strings.Index(hdrVal, "sips:")
		if start < 0 {
			return ""
		}
		start += 5
	} else {
		start += 4
	}
	rest := hdrVal[start:]
	if at := strings.IndexByte(rest, '@'); at >= 0 {
		return strings.TrimSpace(rest[:at])
	}
	return ""
}

func (s *Server) handleRefer(req *sip.Request, tx sip.ServerTransaction) {
	referTo := req.GetHeader("Refer-To")
	if referTo == nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, 400, "Missing Refer-To", nil))
		return
	}
	call, _ := s.lookupCallByRequest(req)
	if call == nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, 481, "Call/Transaction Does Not Exist", nil))
		return
	}
	res202 := sip.NewResponseFromRequest(req, 202, "Accepted", nil)
	sendReferNotify := true
	if rs := req.GetHeader("Refer-Sub"); rs != nil && strings.EqualFold(strings.TrimSpace(rs.Value()), "false") {
		sendReferNotify = false
		res202.AppendHeader(sip.NewHeader("Refer-Sub", "false"))
	}
	_ = tx.Respond(res202)

	if sendReferNotify {
		s.sendReferNotify(req, "active", "SIP/2.0 100 Trying\r\n")
	}

	target := strings.Trim(referTo.Value(), "<>")
	// Check for Attended Transfer (Replaces=call-id...)
	if strings.Contains(target, "Replaces=") {
		s.handleAttendedTransfer(call, target)
		if sendReferNotify {
			s.sendReferNotify(req, "terminated;reason=noresource", "SIP/2.0 200 OK\r\n")
		}
		return
	}

	var targetURI sip.Uri
	if err := sip.ParseUri(target, &targetURI); err != nil || targetURI.User == "" {
		if sendReferNotify {
			s.sendReferNotify(req, "terminated;reason=noresource", "SIP/2.0 400 Bad Request\r\n")
		}
		return
	}

	go func() {
		// Transferring to *70 parks the active call.
		if targetURI.User == "*70" || targetURI.User == "700" {
			orbit := s.parkCall(call)
			log.Printf("sip: parked call %s at orbit %s", call.ID, orbit)
			if sendReferNotify {
				s.sendReferNotify(req, "terminated;reason=noresource", "SIP/2.0 200 OK\r\n")
			}
			return
		}
		log.Printf("sip: blind transfer call %s -> %s", call.ID, targetURI.User)
		if call.LegBClient != nil {
			_ = call.LegBClient.Bye(context.Background())
			_ = call.LegBClient.Close()
			call.LegBClient = nil
		}
		err := s.connectLegB(context.Background(), call, call.FromNumber, targetURI.User, 0)
		if sendReferNotify {
			if err != nil {
				s.sendReferNotify(req, "terminated;reason=noresource", "SIP/2.0 503 Service Unavailable\r\n")
			} else {
				s.sendReferNotify(req, "terminated;reason=noresource", "SIP/2.0 200 OK\r\n")
			}
		}
	}()
}

// sendReferNotify sends an RFC 3515 §2.4.4 NOTIFY (Event: refer, message/sipfrag) to the referrer.
func (s *Server) sendReferNotify(referReq *sip.Request, subState, sipFrag string) {
	if s.client == nil || referReq == nil {
		return
	}
	var targetURI sip.Uri
	if c := referReq.Contact(); c != nil {
		targetURI = c.Address
	} else if f := referReq.From(); f != nil {
		targetURI = f.Address
	}
	if src := referReq.Source(); src != "" {
		if h, pStr, err := net.SplitHostPort(src); err == nil {
			targetURI.Host = h
			if p, err := strconv.Atoi(pStr); err == nil {
				targetURI.Port = p
			}
		}
	}
	notifyReq := sip.NewRequest(sip.NOTIFY, targetURI)
	if t := referReq.To(); t != nil {
		notifyReq.AppendHeader(&sip.FromHeader{Address: t.Address, Params: t.Params})
	}
	if f := referReq.From(); f != nil {
		notifyReq.AppendHeader(&sip.ToHeader{Address: f.Address, Params: f.Params})
	}
	if cid := referReq.CallID(); cid != nil {
		c := sip.CallIDHeader(cid.Value())
		notifyReq.AppendHeader(&c)
	}
	notifyReq.AppendHeader(sip.NewHeader("Event", "refer"))
	notifyReq.AppendHeader(sip.NewHeader("Subscription-State", subState))
	notifyReq.AppendHeader(sip.NewHeader("Content-Type", "message/sipfrag;version=2.0"))
	notifyReq.SetBody([]byte(sipFrag))

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = s.client.Do(ctx, notifyReq)
}

func (s *Server) handleVoicemailRetrieval(ctx context.Context, call *ActiveCall, fromNum string, legALocalPort int) error {
	ext, err := s.store.GetExtensionByNumber(fromNum)
	if err != nil || ext.VoicemailBoxID == nil {
		return fmt.Errorf("no voicemail box assigned to %s", fromNum)
	}
	if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
		return err
	}
	boxID := *ext.VoicemailBoxID
	box, _ := s.store.GetVoicemailBox(boxID)

	digitCh := make(chan string, 16)
	var dtmfDedup media.DTMFDeduplicator
	dtmfPT := byte(101)
	if call.LegAOffer != nil && call.LegAOffer.DTMFPT > 0 {
		dtmfPT = byte(call.LegAOffer.DTMFPT)
	}
	call.Relay.SetLegAPacketHook(func(pkt []byte) {
		if d, ok := dtmfDedup.Accept(pkt, dtmfPT); ok {
			select {
			case digitCh <- d:
			default:
			}
		}
	})
	defer call.Relay.SetLegAPacketHook(nil)

	if box != nil && strings.TrimSpace(box.PIN) != "" {
		prompt := s.resolveGreetingOrTone(nil, "", "vm_pin", "Please enter your voicemail PIN followed by pound.", "", 440, 250)
		if len(prompt) > 0 {
			pCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
			call.Relay.PlayPCMU(pCtx, prompt, false)
			pCancel()
		}
		authed := false
		for attempt := 0; attempt < 3 && !authed; attempt++ {
			var entered strings.Builder
			pinDeadline := time.After(12 * time.Second)
		pinLoop:
			for entered.Len() < 8 {
				select {
				case d := <-digitCh:
					if d == "#" {
						break pinLoop
					}
					entered.WriteString(d)
				case <-pinDeadline:
					break pinLoop
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			if entered.String() == strings.TrimSpace(box.PIN) {
				authed = true
				break
			}
			errTone := media.GenerateBeepPCMU(220, 400)
			eCtx, eCancel := context.WithTimeout(ctx, 500*time.Millisecond)
			call.Relay.PlayPCMU(eCtx, errTone, false)
			eCancel()
		}
		if !authed {
			return fmt.Errorf("voicemail PIN authentication failed for %s", fromNum)
		}
	}

	msgs, _ := s.store.ListVoicemailMessages(boxID)
	if len(msgs) == 0 {
		empty := s.resolveGreetingOrTone(nil, "", "vm_empty", "You have no voicemail messages.", "", 330, 500)
		if len(empty) > 0 {
			call.Relay.PlayPCMU(ctx, empty, false)
		}
		return nil
	}

	idx := 0
	for idx >= 0 && idx < len(msgs) && ctx.Err() == nil {
		var pcmu []byte
		if s3Client := s.currentS3(); msgs[idx].S3Key != "" && s3Client != nil && s3Client.Enabled() {
			if body, _, _, gErr := s3Client.GetObject(ctx, msgs[idx].S3Key); gErr == nil {
				if wavBytes, rErr := io.ReadAll(body); rErr == nil {
					pcmu, _ = media.WAVBytesToPCMU(wavBytes)
				}
				_ = body.Close()
			}
		} else if msgs[idx].FilePath != "" {
			pcmu, _ = media.LoadWAVAsPCMU(msgs[idx].FilePath)
		}

		playCtx, playCancel := context.WithCancel(ctx)
		playDone := make(chan struct{})
		go func() {
			defer close(playDone)
			if len(pcmu) > 0 {
				call.Relay.PlayPCMU(playCtx, pcmu, false)
			}
		}()

		menuDeadline := time.After(15 * time.Second)
		action := "next"
		select {
		case d := <-digitCh:
			playCancel()
			<-playDone
			switch d {
			case "1", "*":
				action = "replay"
			case "4":
				action = "prev"
			case "6", "#":
				action = "next"
			case "7":
				_ = s.store.DeleteVoicemailMessage(msgs[idx].ID, boxID)
				msgs = append(msgs[:idx], msgs[idx+1:]...)
				action = "stay"
			default:
				action = "next"
			}
		case <-playDone:
			playCancel()
			select {
			case d := <-digitCh:
				switch d {
				case "1", "*":
					action = "replay"
				case "4":
					action = "prev"
				case "7":
					_ = s.store.DeleteVoicemailMessage(msgs[idx].ID, boxID)
					msgs = append(msgs[:idx], msgs[idx+1:]...)
					action = "stay"
				default:
					action = "next"
				}
			case <-menuDeadline:
				action = "next"
			case <-ctx.Done():
				return ctx.Err()
			}
		case <-ctx.Done():
			playCancel()
			<-playDone
			return ctx.Err()
		}

		switch action {
		case "prev":
			if idx > 0 {
				idx--
			}
		case "next":
			idx++
		case "replay", "stay":
		}
	}

	_ = s.store.MarkVoicemailHeard(boxID)
	if s.blf != nil {
		s.blf.PublishMWI(fromNum, 0, len(msgs))
	}
	return nil
}

func (s *Server) pickupRingingCall(ctx context.Context, call *ActiveCall, fromNum, targetExt string, legALocalPort int) error {
	s.mu.RLock()
	var ringing *ActiveCall
	for _, c := range s.activeCalls {
		if c.ID == call.ID || c.AnsweredAt != nil || c.Relay == nil {
			continue
		}
		if targetExt == "" || c.ToNumber == targetExt {
			ringing = c
			break
		}
	}
	s.mu.RUnlock()
	if ringing == nil {
		return fmt.Errorf("no ringing call found for pickup (target=%q)", targetExt)
	}
	if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
		return err
	}
	if ringing.LegAServer != nil && ringing.Relay != nil {
		sdpRing := s.buildLegASDP(ringing, ringing.Relay.LegAPort())
		_ = s.respondLegASDP(ringing, sdpRing)
	}
	now := time.Now().UTC()
	ringing.AnsweredAt = &now
	ringing.AnsweredBy = fromNum
	ringing.appendRoute("Picked up by " + fromNum)

	call.Relay.SetLegAPacketHook(func(pkt []byte) {
		ringing.Relay.SendToLegA(pkt)
	})
	ringing.Relay.SetLegAPacketHook(func(pkt []byte) {
		call.Relay.SendToLegA(pkt)
	})
	return nil
}

func (s *Server) handleDialCode(ctx context.Context, call *ActiveCall, fromNum, code string, legALocalPort int) (bool, error) {
	switch {
	case code == "*97":
		return true, s.handleVoicemailRetrieval(ctx, call, fromNum, legALocalPort)

	case strings.HasPrefix(code, "*77") && len(code) == 7:
		// Hot Desk Login: *77<4-digit user ext>
		targetUser := code[3:]
		if _, err := s.store.GetExtensionByNumber(targetUser); err != nil {
			return true, fmt.Errorf("unknown hot-desk extension %s", targetUser)
		}
		s.mu.Lock()
		s.hotdesks[fromNum] = targetUser
		s.mu.Unlock()
		if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
			return true, err
		}
		beep := media.GenerateBeepPCMU(880, 300)
		call.Relay.PlayPCMU(ctx, beep, false)
		return true, nil

	case code == "*78":
		// Hot Desk Logout
		s.mu.Lock()
		delete(s.hotdesks, fromNum)
		s.mu.Unlock()
		if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
			return true, err
		}
		beep := media.GenerateBeepPCMU(440, 300)
		call.Relay.PlayPCMU(ctx, beep, false)
		return true, nil

	case code == "*8" || (strings.HasPrefix(code, "*20") && len(code) == 7):
		// Directed / Group Call Pickup (*8 any ringing, *20<ext> specific ringing extension)
		targetExt := ""
		if strings.HasPrefix(code, "*20") {
			targetExt = code[3:]
		}
		return true, s.pickupRingingCall(ctx, call, fromNum, targetExt, legALocalPort)

	case strings.HasPrefix(code, "*72") && len(code) > 3:
		// Enable Call Forwarding (*72<target>)
		target := code[3:]
		if err := s.store.SetExtensionForwardNoAnswer(fromNum, target); err != nil {
			return true, err
		}
		if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
			return true, err
		}
		call.Relay.PlayPCMU(ctx, media.GenerateBeepPCMU(880, 300), false)
		return true, nil

	case code == "*73":
		// Disable Call Forwarding (*73)
		if err := s.store.SetExtensionForwardNoAnswer(fromNum, ""); err != nil {
			return true, err
		}
		if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
			return true, err
		}
		call.Relay.PlayPCMU(ctx, media.GenerateBeepPCMU(440, 300), false)
		return true, nil

	case strings.HasPrefix(code, "*90") && len(code) == 7:
		// Intercom (auto-answer on target Yealink/SIP phone)
		targetExt := code[3:]
		return true, s.ringExtensionWithHeaders(ctx, call, fromNum, targetExt, legALocalPort,
			sip.NewHeader("Call-Info", fmt.Sprintf("<sip:%s>;answer-after=0", s.advertiseIP())),
			sip.NewHeader("Alert-Info", "Auto Answer"),
		)

	case strings.HasPrefix(code, "*91") && len(code) > 3:
		// Paging Group (auto-answer to all members of Ring Group)
		rgNum := code[3:]
		rg, err := s.store.GetRingGroupByNumber(rgNum)
		if err != nil {
			return true, err
		}
		for _, m := range splitCSV(rg.Members) {
			if m == fromNum {
				continue
			}
			go func(ext string) {
				_ = s.ringExtensionWithHeaders(ctx, call, fromNum, ext, legALocalPort,
					sip.NewHeader("Call-Info", fmt.Sprintf("<sip:%s>;answer-after=0", s.advertiseIP())),
					sip.NewHeader("Alert-Info", "Auto Answer"),
				)
			}(m)
		}
		return true, nil

	case code == "*98":
		// Record personal voicemail greeting and attach as an AudioPrompt.
		ext, err := s.store.GetExtensionByNumber(fromNum)
		if err != nil || ext.VoicemailBoxID == nil {
			return true, fmt.Errorf("no voicemail box assigned to %s", fromNum)
		}
		if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
			return true, err
		}
		if prompt, pErr := media.SynthesizeGreetingPCMU("vm_rec_prompt", "Please record your voicemail greeting after the tone. Hang up when finished."); pErr == nil && len(prompt) > 0 {
			pCtx, pCancel := context.WithTimeout(ctx, 10*time.Second)
			call.Relay.PlayPCMU(pCtx, prompt, false)
			pCancel()
		}
		call.Relay.PlayPCMU(ctx, media.GenerateBeepPCMU(880, 400), false)

		var gMu sync.Mutex
		var pcmSamples []int16
		call.Relay.SetLegAPacketHook(func(pkt []byte) {
			if len(pkt) <= 12 || (pkt[1]&0x7F) != 0 {
				return
			}
			gMu.Lock()
			for _, b := range pkt[12:] {
				pcmSamples = append(pcmSamples, media.ULawToLinear16(b))
			}
			gMu.Unlock()
		})
		select {
		case <-ctx.Done():
		case <-time.After(60 * time.Second):
		}
		call.Relay.SetLegAPacketHook(nil)

		gMu.Lock()
		samples := pcmSamples
		gMu.Unlock()
		if len(samples) > 0 {
			_ = os.MkdirAll("prompts", 0o755)
			filePath := filepath.Join("prompts", fmt.Sprintf("vm_greeting_%s_%d.wav", fromNum, time.Now().Unix()))
			if wErr := writeWAV16(filePath, 8000, samples); wErr == nil {
				pName := fmt.Sprintf("Ext %s Greeting (%s)", fromNum, time.Now().Format("01-02 15:04"))
				if promptID, cErr := s.store.CreateAudioPrompt(store.AudioPrompt{
					Name:     pName,
					FilePath: filePath,
					Kind:     "prompt",
				}); cErr == nil && promptID > 0 {
					if box, bErr := s.store.GetVoicemailBox(*ext.VoicemailBoxID); bErr == nil {
						box.GreetingMode = "prompt"
						box.GreetingPromptID = &promptID
						_ = s.store.UpdateVoicemailBox(*box)
					}
				}
			}
		}
		return true, nil

	case code == "*45":
		// Toggle Queue Agent Login/Logout
		if s.tracker.IsAgentAvailable(fromNum) {
			s.tracker.SetAgentState(fromNum, AgentLoggedOut, "")
		} else {
			s.tracker.SetAgentState(fromNum, AgentAvailable, "")
		}
		if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
			return true, err
		}
		call.Relay.PlayPCMU(ctx, media.GenerateBeepPCMU(660, 250), false)
		return true, nil

	case code == "*46":
		// Toggle Queue Agent Pause
		if s.tracker.IsAgentAvailable(fromNum) {
			s.tracker.SetAgentState(fromNum, AgentPaused, "break")
		} else {
			s.tracker.SetAgentState(fromNum, AgentAvailable, "")
		}
		if err := s.answerLegAForPBXMedia(call, legALocalPort); err != nil {
			return true, err
		}
		call.Relay.PlayPCMU(ctx, media.GenerateBeepPCMU(520, 250), false)
		return true, nil

	case strings.HasPrefix(code, "*70") && len(code) == 4:
		orbit := code[1:] // "701".."709"
		return true, s.retrieveParkedCallLocal(ctx, call, fromNum, orbit, legALocalPort)

	case strings.HasPrefix(code, "*70") && len(code) >= 6:
		// Cross-location pickup: *70<site_code (2+ digits)><1-digit orbit 1..9>
		siteCode := code[3 : len(code)-1]
		orbit := "70" + code[len(code)-1:]
		return true, s.retrieveParkedCallCrossSite(ctx, call, fromNum, siteCode, orbit, legALocalPort)

	case strings.HasPrefix(code, "*80") && len(code) == 4:
		roomID := code[1:] // "800".."809"
		return true, s.joinConference(ctx, call, roomID, legALocalPort)

	case strings.HasPrefix(code, "*55") && len(code) > 3:
		return true, s.whisperOrBarge(ctx, call, code[3:], true, legALocalPort)

	case strings.HasPrefix(code, "*56") && len(code) > 3:
		return true, s.whisperOrBarge(ctx, call, code[3:], false, legALocalPort)

	case strings.HasPrefix(code, "*"):
		if sd, err := s.store.ResolveSpeedDial(fromNum, code); err == nil && sd != nil {
			call.appendRoute("Speed Dial " + sd.Code)
			return true, s.connectLegB(ctx, call, fromNum, sd.Destination, legALocalPort)
		}
	}
	return false, nil
}

func (s *Server) ensureRecording(call *ActiveCall, locked bool) {
	cfg := s.currentConfig()
	s3Client := s.currentS3()
	if !cfg.RecordCalls || s3Client == nil || !s3Client.Enabled() || call.Relay == nil {
		return
	}
	call.mu.Lock()
	defer call.mu.Unlock()
	if locked {
		call.RecordingLocked = true
	}
	if call.Recorder == nil {
		call.Recorder = media.NewCallRecorder()
	}
	if !call.RecordingActive {
		call.Relay.SetLegAPacketHook(call.Recorder.PushLegA)
		call.Relay.SetLegBPacketHook(call.Recorder.PushLegB)
		call.RecordingActive = true
	}
}

func shouldEnforceRecording(ext *store.Extension, call *ActiveCall) bool {
	if ext == nil || call == nil {
		return false
	}
	mode := ext.RecordCallsMode
	if mode == "" {
		if ext.RecordCalls {
			mode = "all"
		} else {
			mode = "off"
		}
	}
	switch mode {
	case "all":
		return true
	case "external":
		return call.Direction == "outbound" || call.Direction == "inbound"
	default:
		return false
	}
}

func (s *Server) trackCall(call *ActiveCall, dialogID string) {
	if s.currentConfig().RecordCalls && call.Relay != nil {
		if fromExt, err := s.store.GetExtensionByNumber(call.FromNumber); err == nil && shouldEnforceRecording(fromExt, call) {
			s.ensureRecording(call, true)
		}
	}
	s.mu.Lock()
	s.activeCalls[call.ID] = call
	if dialogID != "" {
		s.dialogToCall[dialogID] = call
	}
	s.mu.Unlock()
}

func (s *Server) endCall(call *ActiveCall, defaultDisp string) {
	call.mu.Lock()
	if call.closed {
		call.mu.Unlock()
		return
	}
	call.closed = true
	call.mu.Unlock()

	if call.CancelFunc != nil {
		call.CancelFunc()
	}
	if call.holdMOHCancel != nil {
		call.holdMOHCancel()
	}
	byeCtx, byeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer byeCancel()
	if call.LegAServer != nil {
		if err := call.LegAServer.Bye(byeCtx); err != nil {
			log.Printf("sip: LegA Bye failed (call=%s): %v", call.ID, err)
		}
		_ = call.LegAServer.Close()
	}
	if call.LegBClient != nil {
		if err := call.LegBClient.Bye(byeCtx); err != nil {
			log.Printf("sip: LegB Bye failed (call=%s): %v", call.ID, err)
		}
		_ = call.LegBClient.Close()
	}
	if call.LegBWebRTC != "" && s.hub != nil {
		s.hub.NotifyHangup(call.LegBWebRTC, call.ID)
	}
	if call.OnEndWebRTC != nil {
		call.OnEndWebRTC()
	}
	if call.Relay != nil {
		call.Relay.Close()
	}
	if call.Recorder != nil {
		if call.AnsweredAt == nil {
			call.Recorder.Close()
		} else {
			recPath := filepath.Join("recordings", call.ID+".wav")
			go func(r *media.CallRecorder, cID, from, to, path string) {
				defer r.Close()
				dur, err := r.SaveWAV(path)
				if err != nil || dur == 0 {
					return
				}
				storedPath := path
				s3Key := ""
				s3URL := ""
				if s3Client := s.currentS3(); s3Client != nil && s3Client.Enabled() {
					now := time.Now()
					key := fmt.Sprintf("recordings/%s/%s_%s_%s_%s.wav",
						sanitizeS3Part(to),
						now.Format("20060102"),
						now.Format("150405"),
						sanitizeS3Part(from),
						sanitizeS3Part(to),
					)
					if upErr := s3Client.PutFile(context.Background(), key, path, "audio/wav"); upErr == nil {
						s3Key = key
						s3URL = s3Client.ObjectURL(key)
						_ = os.Remove(path)
						storedPath = ""
					} else {
						log.Printf("sip: s3 recording upload failed (call=%s): %v", cID, upErr)
						s.store.InsertEventLog("error", "s3", fmt.Sprintf("Recording upload failed (call=%s): %v", cID, upErr))
					}
				}
				_ = s.store.InsertCallRecording(store.CallRecording{
					CallID:      cID,
					FromNumber:  from,
					ToNumber:    to,
					FilePath:    storedPath,
					S3Key:       s3Key,
					S3URL:       s3URL,
					DurationSec: dur,
				})
			}(call.Recorder, call.ID, call.FromNumber, call.ToNumber, recPath)
		}
	}
	if s.blf != nil {
		s.blf.PublishState(call.FromNumber, BLFIdle)
		s.blf.PublishState(call.ToNumber, BLFIdle)
	}

	s.mu.Lock()
	delete(s.activeCalls, call.ID)
	if call.LegAServer != nil {
		delete(s.dialogToCall, call.LegAServer.ID)
	}
	if call.LegBClient != nil {
		delete(s.dialogToCall, call.LegBClient.ID)
	}
	s.mu.Unlock()

	ended := time.Now().UTC()
	dur := 0
	disp := defaultDisp
	if call.AnsweredAt != nil {
		dur = int(ended.Sub(*call.AnsweredAt).Seconds())
		disp = "answered"
	}
	if call.HangupBy == "" {
		call.HangupBy = "system"
	}
	_ = s.store.InsertCDR(store.CDR{
		CallID:      call.ID,
		Direction:   call.Direction,
		FromNumber:  call.FromNumber,
		ToNumber:    call.ToNumber,
		DIDCalled:   call.DIDCalled,
		RoutePath:   call.RoutePath,
		IVROption:   call.IVROption,
		AnsweredBy:  call.AnsweredBy,
		HangupBy:    call.HangupBy,
		TrunkName:   call.TrunkName,
		StartedAt:   call.StartedAt,
		AnsweredAt:  call.AnsweredAt,
		EndedAt:     &ended,
		DurationSec: dur,
		Disposition: disp,
	})
}

var twilioOriginationCIDRs = []string{
	"54.172.60.0/23",
	"54.244.51.0/24",
	"54.171.127.192/26",
	"35.156.191.128/25",
	"54.65.63.192/26",
	"54.169.127.128/26",
	"54.252.254.64/26",
	"177.71.206.192/26",
}

func (s *Server) matchTrunkBySource(srcIP string) *store.Trunk {
	trunks, err := s.store.ListTrunks()
	if err != nil {
		return nil
	}
	for i := range trunks {
		t := &trunks[i]
		if !t.Enabled {
			continue
		}
		if t.Host == srcIP {
			return t
		}
		for _, cidr := range splitCSV(t.OriginationCIDRs) {
			if security.MatchCIDR(srcIP, cidr) {
				return t
			}
		}
		if strings.HasSuffix(strings.ToLower(t.Host), ".pstn.twilio.com") {
			for _, cidr := range twilioOriginationCIDRs {
				if security.MatchCIDR(srcIP, cidr) {
					return t
				}
			}
		}
		if ips, err := net.LookupHost(t.Host); err == nil {
			for _, ip := range ips {
				if ip == srcIP {
					return t
				}
			}
		}
		// RFC 3263: Check DNS SRV targets for the trunk's transport.
		if srvHost, _ := resolveSIPTarget(t.Host, t.Port, t.Transport); srvHost != "" && srvHost != t.Host {
			if ips, err := net.LookupHost(srvHost); err == nil {
				for _, ip := range ips {
					if ip == srcIP {
						return t
					}
				}
			}
		}
	}
	return nil
}

func csvContains(csv, target string) bool {
	for _, item := range splitCSV(csv) {
		if item == target {
			return true
		}
	}
	return false
}

func (s *Server) isCIDBlacklisted(cid string) (string, bool) {
	entries, err := s.store.ListCIDBlacklist()
	if err != nil {
		return "", false
	}
	norm := dialplan.NormalizeE164(cid, s.cfg.DefaultCountryCode, false)
	for _, e := range entries {
		if matchPattern(e.Pattern, cid) || matchPattern(e.Pattern, norm) {
			return e.Reason, true
		}
	}
	return "", false
}

func (s *Server) applyInboundCIDAndDID(fromNum, toNum, trunkName string) (string, string, int64) {
	normFrom := dialplan.NormalizeE164(fromNum, s.cfg.DefaultCountryCode, false)
	normTo := dialplan.NormalizeE164(toNum, s.cfg.DefaultCountryCode, false)

	// Check inbound CID redirection rules first (bypasses normal DID/IVR/queue routing).
	if cidRules, err := s.store.ListInboundCIDRules(); err == nil {
		for _, r := range cidRules {
			if !r.Enabled {
				continue
			}
			if (matchPattern(r.CIDPattern, fromNum) || matchPattern(r.CIDPattern, normFrom)) &&
				(matchPattern(r.DIDPattern, toNum) || matchPattern(r.DIDPattern, normTo)) {
				if r.DestinationID != "" {
					return normFrom, r.DestinationID, 0
				}
			}
		}
	}

	if routes, err := s.store.ListInboundRoutes(); err == nil {
		for _, r := range routes {
			if r.Enabled && (matchPattern(r.DIDPattern, toNum) || matchPattern(r.DIDPattern, normTo)) && r.DestinationID != "" {
				var locID int64
				if r.LocationID != nil {
					locID = *r.LocationID
				}
				return normFrom, r.DestinationID, locID
			}
		}
	}

	// Check extension Assigned DIDs.
	if exts, err := s.store.ListExtensions(); err == nil {
		for _, e := range exts {
			if e.Enabled && e.AssignedDID != "" {
				normDID := dialplan.NormalizeE164(e.AssignedDID, s.cfg.DefaultCountryCode, false)
				if e.AssignedDID == toNum || normDID == normTo {
					var locID int64
					if e.LocationID != nil {
						locID = *e.LocationID
					}
					return normFrom, e.Number, locID
				}
			}
		}
	}

	// Fallback to the trunk's configured default destination (extension, ring group, IVR, or queue).
	if trunkName != "" {
		if trunks, err := s.store.ListTrunks(); err == nil {
			for _, t := range trunks {
				if t.Name == trunkName && t.DefaultDestID != "" {
					return normFrom, t.DefaultDestID, 0
				}
			}
		}
	}
	return normFrom, toNum, 0
}

func (s *Server) checkOutboundCountryAllowed(e164 string) error {
	records, err := s.store.ListCountryRules()
	if err != nil || len(records) == 0 {
		return nil
	}
	rules := make([]dialplan.CountryRule, 0, len(records))
	for _, r := range records {
		if r.Enabled {
			rules = append(rules, dialplan.CountryRule{
				CountryCode: r.CountryCode,
				Action:      r.Action,
				Description: r.Description,
			})
		}
	}
	if err := dialplan.CheckCountryAllowed(e164, rules); err != nil {
		s.store.InsertEventLog("warn", "filter", fmt.Sprintf("Blocked outbound call to %s: %v", e164, err))
		return err
	}
	return nil
}

func (s *Server) respondLegASDP(call *ActiveCall, sdp []byte) error {
	if call == nil || call.LegAServer == nil {
		return nil
	}
	res := sip.NewSDPResponseFromRequest(call.LegAServer.InviteRequest, sdp)
	contactUri := sip.Uri{User: "sideband", Host: s.advertiseIP(), Port: 5060}
	tr := strings.ToLower(call.LegAServer.InviteRequest.Transport())
	if tr == "tls" {
		if strings.EqualFold(call.LegAServer.InviteRequest.Recipient.Scheme, "sips") {
			contactUri.Scheme = "sips"
		}
		if s.cfg.ACMEDomain != "" {
			contactUri.Host = s.cfg.ACMEDomain
		}
		contactUri.Port = 5061
		contactUri.UriParams = sip.NewParams()
		contactUri.UriParams.Add("transport", "tls")
	} else if tr == "tcp" {
		contactUri.UriParams = sip.NewParams()
		contactUri.UriParams.Add("transport", "tcp")
	}
	res.AppendHeader(&sip.ContactHeader{Address: contactUri})
	s.applySessionTimerHeaders(call.LegAServer.InviteRequest, res)
	return call.LegAServer.WriteResponse(res)
}

// resolveSIPTarget performs RFC 3263 DNS SRV lookup for non-IP SIP trunk hosts.
func resolveSIPTarget(host string, port int, transport string) (string, int) {
	if net.ParseIP(host) != nil {
		return host, port
	}
	service := "sip"
	proto := "udp"
	switch strings.ToLower(transport) {
	case "tcp":
		proto = "tcp"
	case "tls":
		service = "sips"
		proto = "tcp"
	}
	_, addrs, err := net.LookupSRV(service, proto, host)
	if err != nil && service == "sips" {
		_, addrs, err = net.LookupSRV("sip", "tcp", host)
	}
	if err == nil && len(addrs) > 0 {
		sortSRVRecords(addrs)
		target := strings.TrimSuffix(addrs[0].Target, ".")
		if target != "" {
			if port == 0 || port == 5060 || port == 5061 {
				return target, int(addrs[0].Port)
			}
			return target, port
		}
	}
	return host, port
}

// sortSRVRecords orders DNS SRV records by lowest Priority, then highest Weight (RFC 2782 / RFC 3263).
func sortSRVRecords(addrs []*net.SRV) {
	sort.Slice(addrs, func(i, j int) bool {
		if addrs[i].Priority != addrs[j].Priority {
			return addrs[i].Priority < addrs[j].Priority
		}
		return addrs[i].Weight > addrs[j].Weight
	})
}

// resolveSourceAddr honors RFC 3581 Via received/rport parameters when present.
func resolveSourceAddr(req *sip.Request) string {
	src := req.Source()
	via := req.Via()
	if via == nil || via.Params == nil {
		return src
	}
	host, portStr, _ := net.SplitHostPort(src)
	if recv, ok := via.Params.Get("received"); ok && recv != "" {
		host = recv
	}
	if rport, ok := via.Params.Get("rport"); ok && rport != "" {
		portStr = rport
	}
	if host != "" && portStr != "" {
		return net.JoinHostPort(host, portStr)
	}
	return src
}

func (s *Server) buildLegASDP(call *ActiveCall, legALocalPort int) []byte {
	var offer *media.SDPMediaOffer
	if call != nil {
		offer = call.LegAOffer
	}
	if call != nil && call.LegASDESInline != "" {
		return media.BuildSDESAudioSDPAnswer(s.advertiseIP(), legALocalPort, time.Now().Unix(), s.cfg.Codecs, call.LegASDESInline, call.LegASDESTag, offer)
	}
	return media.BuildSDPAudioAnswer(s.advertiseIP(), legALocalPort, time.Now().Unix(), s.cfg.Codecs, offer)
}

var (
	acmeIPMu    sync.Mutex
	acmeIPCache string
	acmeIPAt    time.Time
)

func (s *Server) advertiseIP() string {
	cfg := s.currentConfig()
	if cfg.ExternalIP != "" {
		return cfg.ExternalIP
	}
	if cfg.ACMEDomain != "" {
		acmeIPMu.Lock()
		cached, fresh := acmeIPCache, time.Since(acmeIPAt) < 5*time.Minute
		acmeIPMu.Unlock()
		if fresh && cached != "" {
			return cached
		}
		if ips, err := net.LookupIP(s.cfg.ACMEDomain); err == nil {
			for _, ip := range ips {
				if v4 := ip.To4(); v4 != nil {
					res := v4.String()
					acmeIPMu.Lock()
					acmeIPCache, acmeIPAt = res, time.Now()
					acmeIPMu.Unlock()
					return res
				}
			}
		}
	}
	return detectLocalIP()
}

func (s *Server) loadOrGenerateTLS() (*tls.Config, error) {
	if s.tlsOverride != nil {
		return s.tlsOverride, nil
	}
	if s.cfg.TLSCertFile != "" && s.cfg.TLSKeyFile != "" {
		cert, err := tls.LoadX509KeyPair(s.cfg.TLSCertFile, s.cfg.TLSKeyFile)
		if err != nil {
			return nil, err
		}
		return &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{cert},
		}, nil
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "sideband.local"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{der},
			PrivateKey:  priv,
		}},
	}, nil
}

func parseTargetURI(b ContactBinding) (sip.Uri, error) {
	var uri sip.Uri
	if err := sip.ParseUri(b.ContactURI, &uri); err != nil {
		return uri, err
	}
	if b.SourceAddr != "" {
		if host, portStr, err := net.SplitHostPort(b.SourceAddr); err == nil {
			uri.Host = host
			if p, err := strconv.Atoi(portStr); err == nil {
				uri.Port = p
			}
		}
	}
	return uri, nil
}

func newFromHeader(displayName, user, host string) *sip.FromHeader {
	params := sip.NewParams()
	params.Add("tag", uuid.NewString()[:8])
	return &sip.FromHeader{
		DisplayName: displayName,
		Address:     sip.Uri{User: user, Host: host},
		Params:      params,
	}
}

func matchPattern(pattern, target string) bool {
	if pattern == "*" || pattern == "" || pattern == target {
		return true
	}
	if strings.HasSuffix(pattern, "*") {
		prefix := strings.TrimSuffix(pattern, "*")
		return strings.HasPrefix(target, prefix)
	}
	return false
}

func sourceIP(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}

func detectLocalIP() string {
	conn, err := net.Dial("udp4", "8.8.8.8:80")
	if err != nil {
		return "127.0.0.1"
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String()
}
