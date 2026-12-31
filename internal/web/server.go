package web

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	_ "image/png"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"sideband/internal/config"
	"sideband/internal/phoneimage"
	"sideband/internal/provisioning"
	"sideband/internal/security"
	"sideband/internal/sip"
	"sideband/internal/storage"
	"sideband/internal/store"
	"sideband/internal/webrtc"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static/*
var staticFS embed.FS

// Server serves the unified Admin Console, WebRTC Softphone, and JSON API.
type Server struct {
	cfgPath       string
	cfgMu         sync.RWMutex
	cfg           config.Config
	store         *store.Store
	sip           *sip.Server
	hub           *webrtc.Hub
	s3            *storage.S3Client
	tmpl          *template.Template
	sessionSecret []byte
	loginLimiter  *loginRateLimiter
}

func (s *Server) getConfig() config.Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg
}

func (s *Server) getS3() *storage.S3Client {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.s3
}

// NewServer creates the embedded HTTP server.
func NewServer(cfgPath string, cfg config.Config, st *store.Store, sipSrv *sip.Server, hub *webrtc.Hub) (*Server, error) {
	tmpl, err := template.ParseFS(templateFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	s3 := storage.NewS3Client(storage.S3Config{
		Endpoint:  cfg.S3Endpoint,
		Bucket:    cfg.S3Bucket,
		Region:    cfg.S3Region,
		AccessKey: cfg.S3AccessKey,
		SecretKey: cfg.S3SecretKey,
	})
	return &Server{
		cfgPath:       cfgPath,
		cfg:           cfg,
		store:         st,
		sip:           sipSrv,
		hub:           hub,
		s3:            s3,
		tmpl:          tmpl,
		sessionSecret: newSessionSecret(),
		loginLimiter:  newLoginRateLimiter(10, 5*time.Minute),
	}, nil
}

// Handler returns the configured http.Handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/favicon.svg", s.handleLogoSVG)
	mux.HandleFunc("/static/logo.svg", s.handleLogoSVG)
	mux.HandleFunc("/static/alpine.min.js", s.handleAlpineJS)
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/favicon.svg", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/login", s.handleLogin)
	mux.HandleFunc("/logout", s.handleLogout)
	mux.HandleFunc("/", s.requireAuth(s.handleAdmin))
	mux.HandleFunc("/phone", s.handlePhone)
	mux.HandleFunc("/ws/phone", s.hub.HandleWS)
	mux.HandleFunc("/voip-test", s.handleVoipTest)
	mux.HandleFunc("/ws/voip-test", s.hub.HandleVoipTestWS)
	mux.HandleFunc("/ops/backup", s.requirePerm(security.PermManageSettings, s.handleRunBackup))
	mux.HandleFunc("/ops/retention", s.requirePerm(security.PermManageSettings, s.handleRunRetention))
	mux.HandleFunc("/settings/save", s.requirePerm(security.PermManageSettings, s.handleSaveSettings))
	mux.HandleFunc("/settings/recording", s.requirePerm(security.PermManageSettings, s.handleToggleRecording))
	mux.HandleFunc("/settings/wallpaper", s.requirePerm(security.PermManageSettings, s.handleUploadWallpaper))

	// HTMX / Form actions (role-protected)
	mux.HandleFunc("/extensions/create", s.requirePerm(security.PermManageUsers, s.handleCreateExtension))
	mux.HandleFunc("/extensions/update", s.requirePerm(security.PermManageUsers, s.handleUpdateExtension))
	mux.HandleFunc("/extensions/delete", s.requirePerm(security.PermManageUsers, s.handleDeleteExtension))
	mux.HandleFunc("/extensions/regenerate-sip-secret", s.requirePerm(security.PermManageUsers, s.handleRegenerateSIPSecret))
	mux.HandleFunc("/trunks/create", s.requirePerm(security.PermManageTrunks, s.handleCreateTrunk))
	mux.HandleFunc("/trunks/update", s.requirePerm(security.PermManageTrunks, s.handleUpdateTrunk))
	mux.HandleFunc("/trunks/delete", s.requirePerm(security.PermManageTrunks, s.handleDeleteTrunk))
	mux.HandleFunc("/dids/create", s.requirePerm(security.PermManageTrunks, s.handleCreateDID))
	mux.HandleFunc("/dids/update", s.requirePerm(security.PermManageTrunks, s.handleUpdateDID))
	mux.HandleFunc("/dids/delete", s.requirePerm(security.PermManageTrunks, s.handleDeleteDID))
	mux.HandleFunc("/routes/inbound/create", s.requirePerm(security.PermManageTrunks, s.handleCreateInboundRoute))
	mux.HandleFunc("/routes/outbound/create", s.requirePerm(security.PermManageTrunks, s.handleCreateOutboundRoute))
	mux.HandleFunc("/routes/outbound/update", s.requirePerm(security.PermManageTrunks, s.handleUpdateOutboundRoute))
	mux.HandleFunc("/routes/outbound/delete", s.requirePerm(security.PermManageTrunks, s.handleDeleteOutboundRoute))
	mux.HandleFunc("/routes/country/create", s.requirePerm(security.PermManageTrunks, s.handleCreateCountryRule))
	mux.HandleFunc("/routes/country/bulk", s.requirePerm(security.PermManageTrunks, s.handleBulkCountryRules))
	mux.HandleFunc("/routes/country/delete", s.requirePerm(security.PermManageTrunks, s.handleDeleteCountryRule))
	mux.HandleFunc("/cid/blacklist/create", s.requirePerm(security.PermManageTrunks, s.handleCreateCIDBlacklist))
	mux.HandleFunc("/cid/blacklist/delete", s.requirePerm(security.PermManageTrunks, s.handleDeleteCIDBlacklist))
	mux.HandleFunc("/cid/rules/create", s.requirePerm(security.PermManageTrunks, s.handleCreateInboundCIDRule))
	mux.HandleFunc("/cid/rules/delete", s.requirePerm(security.PermManageTrunks, s.handleDeleteInboundCIDRule))
	mux.HandleFunc("/voicemail/create", s.requirePerm(security.PermManageUsers, s.handleCreateVoicemail))
	mux.HandleFunc("/voicemail/update", s.requirePerm(security.PermManageUsers, s.handleUpdateVoicemail))
	mux.HandleFunc("/locations/create", s.requirePerm(security.PermManageUsers, s.handleCreateLocation))
	mux.HandleFunc("/locations/update", s.requirePerm(security.PermManageUsers, s.handleUpdateLocation))
	mux.HandleFunc("/departments/create", s.requirePerm(security.PermManageUsers, s.handleCreateDepartment))
	mux.HandleFunc("/ringgroups/create", s.requirePerm(security.PermManageRouting, s.handleCreateRingGroup))
	mux.HandleFunc("/ringgroups/update", s.requirePerm(security.PermManageRouting, s.handleUpdateRingGroup))
	mux.HandleFunc("/ringgroups/delete", s.requirePerm(security.PermManageRouting, s.handleDeleteRingGroup))
	mux.HandleFunc("/ivrs/create", s.requirePerm(security.PermManageRouting, s.handleCreateIVR))
	mux.HandleFunc("/ivrs/update", s.requirePerm(security.PermManageRouting, s.handleUpdateIVR))
	mux.HandleFunc("/queues/create", s.requirePerm(security.PermManageRouting, s.handleCreateCallQueue))
	mux.HandleFunc("/queues/update", s.requirePerm(security.PermManageRouting, s.handleUpdateCallQueue))
	mux.HandleFunc("/queues/delete", s.requirePerm(security.PermManageRouting, s.handleDeleteCallQueue))
	mux.HandleFunc("/conferences/create", s.requirePerm(security.PermManageRouting, s.handleCreateConferenceRoom))
	mux.HandleFunc("/conferences/update", s.requirePerm(security.PermManageRouting, s.handleUpdateConferenceRoom))
	mux.HandleFunc("/conferences/delete", s.requirePerm(security.PermManageRouting, s.handleDeleteConferenceRoom))
	mux.HandleFunc("/conferences/rotate", s.requirePerm(security.PermManageRouting, s.handleRotateConferencePIN))

	// Provisioning & Directory endpoints (desk phones fetch /prov/ and /directory/yealink.xml directly)
	mux.HandleFunc("/prov/", s.handleProvisionConfig)
	mux.HandleFunc("/directory/yealink.xml", s.handleYealinkDirectory)
	mux.HandleFunc("/api/phonebook", s.requireAuth(s.handleAPIPhoneBook))
	mux.HandleFunc("/phones/create", s.requirePerm(security.PermManageSettings, s.handleCreateProvisionedPhone))
	mux.HandleFunc("/phones/delete", s.requirePerm(security.PermManageSettings, s.handleDeleteProvisionedPhone))
	mux.HandleFunc("/phones/sync", s.requirePerm(security.PermManageSettings, s.handleSyncPhone))
	mux.HandleFunc("/templates/phone/create", s.requirePerm(security.PermManageSettings, s.handleCreatePhoneTemplate))
	mux.HandleFunc("/templates/phone/update", s.requirePerm(security.PermManageSettings, s.handleUpdatePhoneTemplate))
	mux.HandleFunc("/templates/email/create", s.requirePerm(security.PermManageSettings, s.handleCreateEmailTemplate))
	mux.HandleFunc("/templates/email/update", s.requirePerm(security.PermManageSettings, s.handleUpdateEmailTemplate))
	mux.HandleFunc("/phonebook/create", s.requireAuth(s.handleCreatePhoneBookEntry))
	mux.HandleFunc("/phonebook/delete", s.requireAuth(s.handleDeletePhoneBookEntry))
	mux.HandleFunc("/api/speeddials", s.requireAuth(s.handleAPISpeedDials))
	mux.HandleFunc("/speeddials/create", s.requireAuth(s.handleCreateSpeedDial))
	mux.HandleFunc("/speeddials/delete", s.requireAuth(s.handleDeleteSpeedDial))
	mux.HandleFunc("/security/ip/create", s.requirePerm(security.PermManageSecurity, s.handleCreateIPRule))
	mux.HandleFunc("/security/ip/delete", s.requirePerm(security.PermManageSecurity, s.handleDeleteIPRule))

	// JSON status endpoints
	mux.HandleFunc("/api/status", s.requireAuth(s.handleAPIStatus))
	mux.HandleFunc("/api/parked", s.requireAuth(s.handleAPIParked))
	mux.HandleFunc("/api/parked/pickup", s.requireAuth(s.handleAPIParkedPickup))
	mux.HandleFunc("/api/wallboard", s.requirePerm(security.PermViewReports, s.handleAPIWallboard))
	mux.HandleFunc("/api/events", s.requirePerm(security.PermViewReports, s.handleAPIEvents))
	mux.HandleFunc("/api/agents/state", s.requirePerm(security.PermCallOps, s.handleAPISetAgentState))
	mux.HandleFunc("/api/team", s.requireAuth(s.handleAPITeam))
	mux.HandleFunc("/api/me/presence", s.requireAuth(s.handleAPISetMyPresence))
	mux.HandleFunc("/api/me/settings", s.requireAuth(s.handleAPISetMySettings))
	mux.HandleFunc("/api/me/password", s.requireAuth(s.handleAPISetMyPassword))
	mux.HandleFunc("/api/me/totp/setup", s.requireAuth(s.handleAPITOTPSetup))
	mux.HandleFunc("/api/me/totp/enable", s.requireAuth(s.handleAPITOTPEnable))
	mux.HandleFunc("/api/me/totp/disable", s.requireAuth(s.handleAPITOTPDisable))
	mux.HandleFunc("/voicemail/audio", s.requireAuth(s.handleVoicemailAudio))
	mux.HandleFunc("/voicemail/delete", s.requireAuth(s.handleDeleteVoicemailMessage))
	mux.HandleFunc("/recordings/audio", s.requirePerm(security.PermViewReports, s.handleRecordingAudio))

	return s.adminIPMiddleware(mux)
}

func (s *Server) adminIPMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		// Login, softphone, WebRTC WS, VoIP test, static branding, provisioning, and phonebook endpoints remain reachable by remote endpoints.
		if p == "/login" || p == "/logout" || p == "/phone" || p == "/ws/phone" || p == "/voip-test" || p == "/ws/voip-test" || p == "/favicon.svg" || p == "/favicon.ico" || strings.HasPrefix(p, "/static/") || strings.HasPrefix(p, "/prov/") || p == "/directory/yealink.xml" {
			next.ServeHTTP(w, r)
			return
		}
		clientIP := r.RemoteAddr
		if h, _, err := net.SplitHostPort(clientIP); err == nil {
			clientIP = h
		}
		if rules, err := s.store.ListIPRules(); err == nil && !security.IsAdminAllowed(clientIP, rules) {
			http.Error(w, "Admin Console access restricted by IP", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleLogoSVG(w http.ResponseWriter, r *http.Request) {
	data, err := staticFS.ReadFile("static/logo.svg")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(data)
}

func (s *Server) handleAlpineJS(w http.ResponseWriter, r *http.Request) {
	data, err := staticFS.ReadFile("static/alpine.min.js")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(data)
}

func (s *Server) handleAdmin(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	curUser, _ := s.currentExtension(r)
	curRole := security.RoleUser
	if curUser != nil && curUser.Role != "" {
		curRole = security.Role(curUser.Role)
	}
	canCallOps := security.HasPermission(curRole, security.PermCallOps)
	canWhisperBarge := security.HasPermission(curRole, security.PermWhisperBarge)
	canViewReports := security.HasPermission(curRole, security.PermViewReports)
	canManageRouting := security.HasPermission(curRole, security.PermManageRouting)
	canManageUsers := security.HasPermission(curRole, security.PermManageUsers)
	canManageTrunks := security.HasPermission(curRole, security.PermManageTrunks)
	canManageSecurity := security.HasPermission(curRole, security.PermManageSecurity)
	canManageSettings := security.HasPermission(curRole, security.PermManageSettings)

	// Base end-user workspace data (Team, Contacts, My Calls, My Voicemail, Speed Dials).
	exts, _ := s.store.ListExtensions()
	locs, _ := s.store.ListLocations()
	var (
		vms            []store.VoicemailBox
		trunks         []store.Trunk
		dids           []store.DID
		prompts        []store.AudioPrompt
		inRoutes       []store.InboundRoute
		outRoutes      []store.OutboundRoute
		countryRules   []store.CountryRuleRecord
		cidBlacklist   []store.CIDBlacklistEntry
		cidRules       []store.InboundCIDRule
		depts          []store.Department
		ringGroups     []store.RingGroup
		ivrs           []store.IVR
		queues         []store.CallQueue
		confRooms      []store.ConferenceRoom
		phones         []store.ProvisionedPhone
		phoneTemplates []store.PhoneTemplate
		emailTemplates []store.EmailTemplate
		phoneBook      []store.PhoneBookEntry
		ipRules        []security.IPRule
		stats          store.CallStats
		auditLogs      []store.AuditLog
		eventLogs      []store.EventLog
		recordings     []store.CallRecording
		cdrs           []store.CDR
		nextSiteCode   string
	)
	if canManageUsers || canManageRouting {
		vms, _ = s.store.ListVoicemailBoxes()
		prompts, _ = s.store.ListAudioPrompts()
	}
	if canManageUsers {
		depts, _ = s.store.ListDepartments()
		nextSiteCode, _ = s.store.NextAvailableSiteCode()
	}
	if canManageTrunks || canManageUsers || canManageRouting {
		dids, _ = s.store.ListDIDs()
	}
	if canManageTrunks {
		trunks, _ = s.store.ListTrunks()
		inRoutes, _ = s.store.ListInboundRoutes()
		outRoutes, _ = s.store.ListOutboundRoutes()
		countryRules, _ = s.store.ListCountryRules()
		cidBlacklist, _ = s.store.ListCIDBlacklist()
		cidRules, _ = s.store.ListInboundCIDRules()
	}
	if canManageRouting || canManageTrunks || canManageUsers {
		ringGroups, _ = s.store.ListRingGroups()
		ivrs, _ = s.store.ListIVRs()
		queues, _ = s.store.ListCallQueues()
		confRooms, _ = s.store.ListConferenceRooms()
	}
	if canManageSettings || canManageUsers {
		phones, _ = s.store.ListProvisionedPhones()
		phoneTemplates, _ = s.store.ListPhoneTemplates()
	}
	if canManageSettings {
		emailTemplates, _ = s.store.ListEmailTemplates()
	}
	if canManageSecurity {
		ipRules, _ = s.store.ListIPRules()
	}
	if canViewReports {
		stats, _ = s.store.GetCallStats(30)
		auditLogs, _ = s.store.ListAuditLogs(30)
		eventLogs, _ = s.store.ListEventLogs(30)
		recordings, _ = s.store.ListCallRecordings(30)
		cdrs, _ = s.store.ListRecentCDRs(25)
	}

	var myCalls []store.CDR
	var myVoicemails []store.VoicemailMessage
	var speedDials []store.SpeedDial
	if curUser != nil {
		speedDials, _ = s.store.ListSpeedDials(curUser.Number)
	} else {
		speedDials, _ = s.store.ListSpeedDials("")
	}
	var myDIDs []store.DID
	var myVMBox *store.VoicemailBox
	var myVMPIN string
	if curUser != nil {
		myCalls, _ = s.store.ListCDRsForExtension(curUser.Number, 50)
		myDIDs, _ = s.store.ListDIDsForExtension(curUser.Number)
		phoneBook, _ = s.store.ListPhoneBookForUser(curUser.Number)
		if curUser.VoicemailBoxID != nil {
			myVoicemails, _ = s.store.ListVoicemailMessages(*curUser.VoicemailBoxID)
			if vb, err := s.store.GetVoicemailBox(*curUser.VoicemailBoxID); err == nil {
				myVMBox = vb
				myVMPIN = vb.PIN
			}
		}
	} else {
		phoneBook, _ = s.store.ListPhoneBookEntries()
	}
	defaultTab := "team"

	var cfgForTemplate config.Config
	var codecsCSV string
	if canManageSettings {
		cfgForTemplate = s.getConfig()
		codecsCSV = strings.Join(cfgForTemplate.Codecs, ",")
	}
	var regs []sip.ContactBinding
	var activeCalls []sip.ActiveCallSummary
	if s.sip != nil {
		regs = s.sip.Registrar().AllBindings()
		activeCalls = s.sip.ActiveCallsSnapshot()
	}

	data := map[string]any{
		"CurrentUser":  curUser,
		"CurrentRole":  string(curRole),
		"DefaultTab":   defaultTab,
		"MyCalls":      myCalls,
		"MyDIDs":       myDIDs,
		"MyVoicemails": myVoicemails,
		"MyVMBox":      myVMBox,
		"MyVMPIN":      myVMPIN,
		"SpeedDials":   speedDials,
		"AllRoles":     security.AllRoles(),
		"Can": map[string]bool{
			"CallOps":        canCallOps,
			"WhisperBarge":   canWhisperBarge,
			"ViewReports":    canViewReports,
			"ManageRouting":  canManageRouting,
			"ManageUsers":    canManageUsers,
			"ManageTrunks":   canManageTrunks,
			"ManageSecurity": canManageSecurity,
			"ManageSettings": canManageSettings,
		},
		"Extensions":        exts,
		"Locations":         locs,
		"NextSiteCode":      nextSiteCode,
		"VoicemailBoxes":    vms,
		"Trunks":            trunks,
		"DIDs":              dids,
		"AudioPrompts":      prompts,
		"InboundRoutes":     inRoutes,
		"OutboundRoutes":    outRoutes,
		"CountryRules":      countryRules,
		"CIDBlacklist":      cidBlacklist,
		"InboundCIDRules":   cidRules,
		"Departments":       depts,
		"RingGroups":        ringGroups,
		"IVRs":              ivrs,
		"CallQueues":        queues,
		"ConferenceRooms":   confRooms,
		"ProvisionedPhones": phones,
		"PhoneTemplates":    phoneTemplates,
		"EmailTemplates":    emailTemplates,
		"PhoneBook":         phoneBook,
		"IPRules":           ipRules,
		"Stats":             stats,
		"AuditLogs":         auditLogs,
		"EventLogs":         eventLogs,
		"Recordings":        recordings,
		"S3Enabled":         s.isS3Configured(),
		"Config":            cfgForTemplate,
		"ConfigPath":        s.cfgPath,
		"CodecsCSV":         codecsCSV,
		"TrunkPresets":      provisioning.BuiltinTrunkPresets(),
		"CDRs":              cdrs,
		"Registrations":     regs,
		"ActiveCalls":       activeCalls,
		"AssignmentsJSON":   buildAssignmentsJSON(exts, locs, dids, ringGroups, queues, ivrs, cidRules),
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "index.html", data); err != nil {
		log.Printf("web: render index.html: %v", err)
	}
}

func (s *Server) handlePhone(w http.ResponseWriter, r *http.Request) {
	curUser, _ := s.currentExtension(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.tmpl.ExecuteTemplate(w, "phone.html", curUser)
}

func (s *Server) handleAPIStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"registrations": s.sip.Registrar().AllBindings(),
		"active_calls":  s.sip.ActiveCallsSnapshot(),
	})
}

func (s *Server) handleCreateExtension(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	actor, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	targetRole := security.Role(strings.TrimSpace(r.FormValue("role")))
	if targetRole == "" {
		targetRole = security.RoleUser
	}
	if !security.CanManageRole(security.Role(actor.Role), targetRole) {
		http.Error(w, "Forbidden: cannot assign a role higher than your own", http.StatusForbidden)
		return
	}
	var locID, vmID *int64
	if v, err := strconv.ParseInt(r.FormValue("location_id"), 10, 64); err == nil && v > 0 {
		locID = &v
	}
	if v, err := strconv.ParseInt(r.FormValue("voicemail_box_id"), 10, 64); err == nil && v > 0 {
		vmID = &v
	}
	recMode := r.FormValue("record_calls_mode")
	if recMode == "" {
		if r.FormValue("record_calls") == "on" || r.FormValue("record_calls") == "1" {
			recMode = "all"
		} else {
			recMode = "off"
		}
	}
	sipSecret, err := generateSIPSecret()
	if err != nil {
		http.Error(w, "failed to generate SIP secret", http.StatusInternalServerError)
		return
	}
	webPass := r.FormValue("web_password")
	if webPass == "" {
		webPass, err = generateWebPassword()
		if err != nil {
			http.Error(w, "failed to generate user password", http.StatusInternalServerError)
			return
		}
	} else if len(webPass) < 8 {
		http.Error(w, "user password must be at least 8 characters", http.StatusBadRequest)
		return
	}
	webPassHash, err := hashWebPassword(webPass)
	if err != nil {
		http.Error(w, "failed to hash user password", http.StatusInternalServerError)
		return
	}
	authID := strings.TrimSpace(r.FormValue("auth_id"))
	if authID == "" {
		authID, err = generateSIPAuthID()
		if err != nil {
			http.Error(w, "failed to generate SIP auth ID", http.StatusInternalServerError)
			return
		}
	}
	_, err = s.store.CreateExtension(store.Extension{
		Number:           r.FormValue("number"),
		FirstName:        r.FormValue("first_name"),
		LastName:         r.FormValue("last_name"),
		Email:            r.FormValue("email"),
		MobileNumber:     r.FormValue("mobile_number"),
		AssignedDID:      r.FormValue("assigned_did"),
		OutboundCID:      r.FormValue("outbound_cid"),
		Role:             r.FormValue("role"),
		SIPSecret:        sipSecret,
		AuthID:           authID,
		WebPasswordHash:  webPassHash,
		CallerID:         r.FormValue("caller_id"),
		LocationID:       locID,
		VoicemailBoxID:   vmID,
		MaxContacts:      5,
		VoicemailEnabled: true,
		RecordCallsMode:  recMode,
		RecordCalls:      recMode != "off",
		Enabled:          true,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.store.InsertAuditLog(actor.Number, "create_extension", r.FormValue("number"), "")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleUpdateExtension(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	actor, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	existing, existingErr := s.store.GetExtensionByID(id)
	if existingErr == nil {
		if !security.CanManageRole(security.Role(actor.Role), security.Role(existing.Role)) {
			http.Error(w, "Forbidden: cannot modify an extension with a higher role", http.StatusForbidden)
			return
		}
	}
	targetRole := security.Role(strings.TrimSpace(r.FormValue("role")))
	if targetRole != "" && !security.CanManageRole(security.Role(actor.Role), targetRole) {
		http.Error(w, "Forbidden: cannot assign a role higher than your own", http.StatusForbidden)
		return
	}
	webPass := r.FormValue("web_password")
	var webPassHash string
	if webPass != "" {
		if len(webPass) < 8 {
			http.Error(w, "user password must be at least 8 characters", http.StatusBadRequest)
			return
		}
		var err error
		webPassHash, err = hashWebPassword(webPass)
		if err != nil {
			http.Error(w, "failed to hash user password", http.StatusInternalServerError)
			return
		}
	}
	var locID, vmID *int64
	if v, err := strconv.ParseInt(r.FormValue("location_id"), 10, 64); err == nil && v > 0 {
		locID = &v
	}
	if v, err := strconv.ParseInt(r.FormValue("voicemail_box_id"), 10, 64); err == nil && v > 0 {
		vmID = &v
	}
	recMode := r.FormValue("record_calls_mode")
	if recMode == "" {
		if r.FormValue("record_calls") == "on" || r.FormValue("record_calls") == "1" {
			recMode = "all"
		} else {
			recMode = "off"
		}
	}
	assignedDIDs := r.FormValue("assigned_dids")
	assignedDID := r.FormValue("assigned_did")
	if assignedDIDs != "" {
		parts := strings.Split(assignedDIDs, ",")
		if len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
			assignedDID = strings.TrimSpace(parts[0])
		}
	}
	authID := ""
	if existingErr == nil {
		authID = existing.AuthID
	}
	if r.Form.Has("auth_id") {
		authID = strings.TrimSpace(r.FormValue("auth_id"))
	}
	if err := s.store.UpdateExtension(store.Extension{
		ID:               id,
		AuthID:           authID,
		FirstName:        r.FormValue("first_name"),
		LastName:         r.FormValue("last_name"),
		Email:            r.FormValue("email"),
		MobileNumber:     r.FormValue("mobile_number"),
		AssignedDID:      assignedDID,
		OutboundCID:      r.FormValue("outbound_cid"),
		Role:             r.FormValue("role"),
		CallerID:         r.FormValue("caller_id"),
		LocationID:       locID,
		VoicemailBoxID:   vmID,
		ForwardingJSON:   r.FormValue("forwarding_json"),
		ScheduleJSON:     r.FormValue("schedule_json"),
		BLFKeysJSON:      r.FormValue("blf_keys_json"),
		VoicemailEnabled: isFormChecked(r, "voicemail_enabled"),
		RecordCallsMode:  recMode,
		RecordCalls:      recMode != "off",
	}); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if webPassHash != "" && existingErr == nil {
		if err := s.store.SetExtensionWebPassword(existing.Number, webPassHash); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.store.InsertAuditLog(actor.Number, "reset_web_password", "extension:"+existing.Number, "Admin updated user web password")
	}
	if r.Form.Has("assigned_dids") {
		_ = s.store.SetExtensionDIDs(id, assignedDIDs)
	}
	// Update linked Voicemail Box settings if provided.
	if extNum := strings.TrimSpace(r.FormValue("ext_number")); extNum != "" {
		if extRec, eErr := s.store.GetExtensionByNumber(extNum); eErr == nil && extRec.VoicemailBoxID != nil {
			if box, bErr := s.store.GetVoicemailBox(*extRec.VoicemailBoxID); bErr == nil {
				pin := strings.TrimSpace(r.FormValue("vm_pin"))
				if len(pin) >= 4 && len(pin) <= 8 {
					box.PIN = pin
				}
				if em := r.FormValue("vm_email_mode"); em != "" {
					box.EmailMode = em
				}
				if gm := r.FormValue("vm_greeting_mode"); gm != "" {
					box.GreetingMode = gm
				}
				box.GreetingPromptID = parseOptInt64(r.FormValue("vm_greeting_prompt_id"))
				box.TTSText = r.FormValue("vm_tts_text")
				if extRec.Email != "" {
					box.EmailTo = extRec.Email
				}
				_ = s.store.UpdateVoicemailBox(*box)
			}
		}
	}
	s.store.InsertAuditLog(actor.Number, "update_extension", strconv.FormatInt(id, 10), "")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleRegenerateSIPSecret(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	actor, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("id")), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid extension id", http.StatusBadRequest)
		return
	}
	existing, err := s.store.GetExtensionByID(id)
	if err != nil {
		http.Error(w, "extension not found", http.StatusNotFound)
		return
	}
	if !security.CanManageRole(security.Role(actor.Role), security.Role(existing.Role)) {
		http.Error(w, "Forbidden: cannot modify an extension with a higher role", http.StatusForbidden)
		return
	}
	newSecret, err := generateSIPSecret()
	if err != nil {
		http.Error(w, "failed to generate SIP secret", http.StatusInternalServerError)
		return
	}
	var newAuthID string
	for attempt := 0; attempt < 5; attempt++ {
		cand, gErr := generateSIPAuthID()
		if gErr != nil {
			http.Error(w, "failed to generate SIP auth ID", http.StatusInternalServerError)
			return
		}
		if err = s.store.SetExtensionSIPCredentials(existing.ID, cand, newSecret); err == nil {
			newAuthID = cand
			break
		}
	}
	if newAuthID == "" {
		http.Error(w, "failed to rotate SIP credentials: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.store.InsertAuditLog(actor.Number, "regenerate_sip_secret", "extension:"+existing.Number, "Regenerated SIP auth ID and password")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":         true,
		"sip_secret": newSecret,
		"auth_id":    newAuthID,
	})
}

func (s *Server) handleDeleteExtension(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	actor, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
		if existing, gErr := s.store.GetExtensionByID(id); gErr == nil {
			if !security.CanManageRole(security.Role(actor.Role), security.Role(existing.Role)) {
				http.Error(w, "Forbidden: cannot delete an extension with a higher role", http.StatusForbidden)
				return
			}
		}
		_ = s.store.DeleteExtension(id)
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateTrunk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	port, _ := strconv.Atoi(r.FormValue("port"))
	_, err := s.store.CreateTrunk(store.Trunk{
		Name:             r.FormValue("name"),
		Host:             r.FormValue("host"),
		Port:             port,
		Transport:        r.FormValue("transport"),
		Username:         r.FormValue("username"),
		Password:         r.FormValue("password"),
		FromDomain:       r.FormValue("from_domain"),
		DefaultCID:       r.FormValue("default_cid"),
		OriginationCIDRs: r.FormValue("origination_cidrs"),
		Codecs:           r.FormValue("codecs"),
		IsSBCGateway:     isFormChecked(r, "is_sbc_gateway"),
		SecureRTP:        isFormChecked(r, "secure_rtp"),
		DefaultDestType:  r.FormValue("default_dest_type"),
		DefaultDestID:    r.FormValue("default_dest_id"),
		Enabled:          true,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleUpdateTrunk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	port, _ := strconv.Atoi(r.FormValue("port"))
	if err := s.store.UpdateTrunk(store.Trunk{
		ID:               id,
		Name:             r.FormValue("name"),
		Host:             r.FormValue("host"),
		Port:             port,
		Transport:        r.FormValue("transport"),
		Username:         r.FormValue("username"),
		Password:         r.FormValue("password"),
		FromDomain:       r.FormValue("from_domain"),
		DefaultCID:       r.FormValue("default_cid"),
		OriginationCIDRs: r.FormValue("origination_cidrs"),
		Codecs:           r.FormValue("codecs"),
		IsSBCGateway:     isFormChecked(r, "is_sbc_gateway"),
		SecureRTP:        isFormChecked(r, "secure_rtp"),
		DefaultDestType:  r.FormValue("default_dest_type"),
		DefaultDestID:    r.FormValue("default_dest_id"),
	}); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.store.InsertAuditLog("admin", "update_trunk", strconv.FormatInt(id, 10), r.FormValue("name"))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func isFormChecked(r *http.Request, name string) bool {
	v := strings.ToLower(strings.TrimSpace(r.FormValue(name)))
	return v == "on" || v == "true" || v == "1" || v == "yes"
}

func (s *Server) handleDeleteTrunk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
		_ = s.store.DeleteTrunk(id)
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateInboundRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var trunkID *int64
	if v, err := strconv.ParseInt(r.FormValue("trunk_id"), 10, 64); err == nil && v > 0 {
		trunkID = &v
	}
	_, err := s.store.CreateInboundRoute(store.InboundRoute{
		Name:            r.FormValue("name"),
		DIDPattern:      r.FormValue("did_pattern"),
		TrunkID:         trunkID,
		DestinationType: "extension",
		DestinationID:   r.FormValue("destination_id"),
		Priority:        100,
		Enabled:         true,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.store.SyncDIDFromInboundRoute(r.FormValue("did_pattern"), r.FormValue("name"), "extension", r.FormValue("destination_id"), trunkID)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func parseOutboundRouteForm(r *http.Request) store.OutboundRoute {
	trunkID, _ := strconv.ParseInt(r.FormValue("trunk_id"), 10, 64)
	strip, _ := strconv.Atoi(r.FormValue("strip_digits"))
	numLen, _ := strconv.Atoi(r.FormValue("number_length"))
	priority, _ := strconv.Atoi(r.FormValue("priority"))
	if priority <= 0 {
		priority = 100
	}
	var fbID *int64
	if v, err := strconv.ParseInt(r.FormValue("failover_trunk_id"), 10, 64); err == nil && v > 0 {
		fbID = &v
	}
	return store.OutboundRoute{
		Name:            r.FormValue("name"),
		Pattern:         r.FormValue("pattern"),
		FromExtensions:  r.FormValue("from_extensions"),
		NumberLength:    numLen,
		TrunkID:         trunkID,
		FailoverTrunkID: fbID,
		StripDigits:     strip,
		Prepend:         r.FormValue("prepend"),
		Priority:        priority,
		Enabled:         true,
	}
}

func (s *Server) handleCreateOutboundRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, err := s.store.CreateOutboundRoute(parseOutboundRouteForm(r)); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleUpdateOutboundRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id, err := strconv.ParseInt(r.FormValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid outbound route id", http.StatusBadRequest)
		return
	}
	route := parseOutboundRouteForm(r)
	route.ID = id
	if err := s.store.UpdateOutboundRoute(route); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleDeleteOutboundRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
			_ = s.store.DeleteOutboundRoute(id)
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateDID(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		tType := r.FormValue("target_type")
		tID := strings.TrimSpace(r.FormValue("target_id"))
		assigned := ""
		if tType == "extension" && tID != "" {
			assigned = tID
		}
		if _, err := s.store.CreateDID(store.DID{
			Number:     r.FormValue("number"),
			Label:      r.FormValue("label"),
			TrunkID:    parseOptInt64(r.FormValue("trunk_id")),
			AssignedTo: assigned,
			TargetType: tType,
			TargetID:   tID,
		}); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleUpdateDID(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		tType := r.FormValue("target_type")
		tID := strings.TrimSpace(r.FormValue("target_id"))
		assigned := ""
		if tType == "extension" && tID != "" {
			assigned = tID
		}
		if err := s.store.UpdateDID(store.DID{
			ID:         id,
			Number:     r.FormValue("number"),
			Label:      r.FormValue("label"),
			TrunkID:    parseOptInt64(r.FormValue("trunk_id")),
			AssignedTo: assigned,
			TargetType: tType,
			TargetID:   tID,
		}); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleDeleteDID(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
			_ = s.store.DeleteDID(id)
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateVoicemail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_, err := s.store.CreateVoicemailBox(store.VoicemailBox{
		Name:    r.FormValue("name"),
		PIN:     r.FormValue("pin"),
		EmailTo: r.FormValue("email_to"),
		TTSText: r.FormValue("tts_text"),
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateLocation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_, err := s.store.CreateLocation(store.Location{
		Name:             r.FormValue("name"),
		SiteCode:         r.FormValue("site_code"),
		Timezone:         r.FormValue("timezone"),
		DefaultCallerID:  r.FormValue("default_caller_id"),
		EmergencyCID:     r.FormValue("emergency_cid"),
		ReceptionistType: strings.TrimSpace(r.FormValue("receptionist_type")),
		ReceptionistID:   strings.TrimSpace(r.FormValue("receptionist_id")),
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleAPIParked(w http.ResponseWriter, r *http.Request) {
	cur, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ext := cur.Number
	if reqExt := strings.TrimSpace(r.URL.Query().Get("ext")); reqExt != "" && reqExt != cur.Number {
		if !security.HasPermission(security.Role(cur.Role), security.PermCallOps) {
			http.Error(w, "Forbidden: cannot view parked calls for another extension", http.StatusForbidden)
			return
		}
		ext = reqExt
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.sip.ListParkedCallsForExtension(ext))
}

func (s *Server) handleAPIParkedPickup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cur, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ext := cur.Number
	if reqExt := strings.TrimSpace(r.FormValue("ext")); reqExt != "" && reqExt != cur.Number {
		if !security.HasPermission(security.Role(cur.Role), security.PermCallOps) {
			http.Error(w, "Forbidden: cannot pick up parked calls for another extension", http.StatusForbidden)
			return
		}
		ext = reqExt
	}
	key := r.FormValue("key")
	if err := s.sip.PickupParkedToExtension(ext, key); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleProvisionConfig(w http.ResponseWriter, r *http.Request) {
	file := strings.TrimPrefix(r.URL.Path, "/prov/")
	if file == "wallpaper.jpg" {
		s.servePhoneWallpaper(w, r)
		return
	}
	if strings.HasPrefix(file, "wallpaper-") {
		s.serveWallpaperVariant(w, r, file)
		return
	}
	if file == "rps" {
		mac := store.NormalizeMAC(r.URL.Query().Get("mac"))
		if mac == "" {
			http.Error(w, "missing mac parameter", http.StatusBadRequest)
			return
		}
		http.Redirect(w, r, "/prov/"+mac+".cfg", http.StatusFound)
		return
	}
	mac := strings.TrimSuffix(strings.TrimSuffix(file, ".cfg"), ".xml")
	mac = strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(mac, "cfg"), "spa"), "snom-")
	if mac == "" || mac == "y000000000000" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("#!version:1.0.0.1\n# Sideband PBX Common Boot Config\n"))
		return
	}
	clientIP := clientIPFromRequest(r)
	phone, ext, tmpl, err := s.store.GetProvisionedPhoneByMAC(mac)
	if err != nil {
		s.store.InsertEventLog("warn", "provisioning", fmt.Sprintf("Unknown phone MAC %s requested %s from %s", mac, r.URL.Path, clientIP))
		http.NotFound(w, r)
		return
	}
	host := r.Host
	if h, _, splitErr := net.SplitHostPort(host); splitErr == nil {
		host = h
	}
	scheme := "http"
	if isHTTPSRequest(r) {
		scheme = "https"
	}
	dirURL := scheme + "://" + r.Host + "/directory/yealink.xml"
	wallpaperURL := ""
	if prof, ok := phoneimage.ProfileFor(phone.Vendor, phone.Model); ok {
		wallpaperURL = scheme + "://" + r.Host + "/prov/" + prof.FileName()
	}
	rendered, err := provisioning.RenderPhoneConfig(phone, ext, tmpl, host, 5060, "udp", dirURL, wallpaperURL)
	if err != nil {
		s.store.InsertEventLog("error", "provisioning", fmt.Sprintf("Failed rendering %s config for ext %s (MAC %s): %v", phone.Vendor, ext.Number, phone.MAC, err))
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.store.InsertEventLog("info", "provisioning", fmt.Sprintf("Served %s %s config for ext %s (MAC %s) to %s", phone.Vendor, phone.Model, ext.Number, phone.MAC, clientIP))
	if strings.HasPrefix(strings.TrimSpace(rendered), "<") {
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	_, _ = w.Write([]byte(rendered))
}

func (s *Server) servePhoneWallpaper(w http.ResponseWriter, r *http.Request) {
	if data, err := os.ReadFile(customWallpaperPath); err == nil && len(data) > 0 {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = w.Write(data)
		return
	}
	data, err := staticFS.ReadFile("static/wallpaper.jpg")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(data)
}

func (s *Server) handleUploadWallpaper(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.FormValue("reset") == "1" {
		_ = os.Remove(customWallpaperPath)
		resetWallpaperVariants()
		s.store.InsertAuditLog("admin", "reset_wallpaper", customWallpaperPath, "Reverted to built-in Sideband wallpaper")
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		http.Error(w, "invalid upload: "+err.Error(), http.StatusBadRequest)
		return
	}
	f, _, err := r.FormFile("wallpaper")
	if err != nil {
		http.Error(w, "missing wallpaper image file", http.StatusBadRequest)
		return
	}
	defer f.Close()

	img, err := decodeWallpaperUpload(f)
	if err != nil {
		http.Error(w, "unsupported or invalid image (use a JPG or PNG, 160x120 to 6000x6000): "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := saveCustomWallpaper(img); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	n, err := prepareAllWallpaperVariants(img)
	if err != nil {
		http.Error(w, "converted "+strconv.Itoa(n)+" phone image sizes, then failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.store.InsertAuditLog("admin", "upload_wallpaper", customWallpaperPath, fmt.Sprintf("Updated desk phone wallpaper (%d phone-specific variants prepared)", n))
	s.store.InsertAuditLog("admin", "upload_wallpaper", customWallpaperPath, "Updated desk phone wallpaper")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleYealinkDirectory(w http.ResponseWriter, r *http.Request) {
	exts, _ := s.store.ListExtensions()
	entries, _ := s.store.ListPhoneBookEntries()
	xmlBytes, err := provisioning.RenderYealinkDirectoryXML(exts, entries)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, _ = w.Write(xmlBytes)
}

func (s *Server) handleAPIPhoneBook(w http.ResponseWriter, r *http.Request) {
	exts, _ := s.store.ListExtensions()
	entries, _ := s.store.ListPhoneBookEntries()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"extensions": exts,
		"contacts":   entries,
	})
}

func (s *Server) handleSyncPhone(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	extNum := strings.TrimSpace(r.FormValue("extension"))
	if extNum == "" {
		if mac := store.NormalizeMAC(r.FormValue("mac")); mac != "" {
			if _, ext, _, err := s.store.GetProvisionedPhoneByMAC(mac); err == nil && ext != nil {
				extNum = ext.Number
			}
		}
	}
	if extNum == "" || s.sip == nil {
		http.Error(w, "extension or sip server missing", http.StatusBadRequest)
		return
	}
	reboot := r.FormValue("reboot") == "true" || r.FormValue("reboot") == "1"
	sent, err := s.sip.NotifyPhoneCheckSync(extNum, reboot)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	actor := "admin"
	if cur, ok := s.currentExtension(r); ok {
		actor = cur.Number
	}
	s.store.InsertAuditLog(actor, "phone_check_sync", "extension:"+extNum, fmt.Sprintf("Sent check-sync (reboot=%v) to %d endpoint(s)", reboot, sent))
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "notified": sent, "reboot": reboot})
}

func (s *Server) handleAPISpeedDials(w http.ResponseWriter, r *http.Request) {
	ext, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	list, err := s.store.ListSpeedDials(ext.Number)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(list)
}

func (s *Server) handleCreateSpeedDial(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ext, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	owner := ext.Number
	if r.FormValue("scope") == "system" && security.HasPermission(security.Role(ext.Role), security.PermManageRouting) {
		owner = ""
	}
	if _, err := s.store.CreateSpeedDial(store.SpeedDial{
		Code:        r.FormValue("code"),
		OwnerExt:    owner,
		Destination: r.FormValue("destination"),
		Label:       r.FormValue("label"),
	}); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleDeleteSpeedDial(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cur, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	if id > 0 {
		sd, err := s.store.GetSpeedDial(id)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		isAdmin := security.HasPermission(security.Role(cur.Role), security.PermManageRouting)
		if sd.OwnerExt == "" && !isAdmin {
			http.Error(w, "Forbidden: cannot delete system speed dial", http.StatusForbidden)
			return
		}
		if sd.OwnerExt != "" && sd.OwnerExt != cur.Number && !isAdmin {
			http.Error(w, "Forbidden: cannot delete another user's speed dial", http.StatusForbidden)
			return
		}
		_ = s.store.DeleteSpeedDial(id)
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateProvisionedPhone(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		extID, _ := strconv.ParseInt(r.FormValue("extension_id"), 10, 64)
		tmplID, _ := strconv.ParseInt(r.FormValue("template_id"), 10, 64)
		vendor := strings.TrimSpace(r.FormValue("vendor"))
		model := strings.TrimSpace(r.FormValue("model"))
		if tmplID <= 0 && vendor != "" && model != "" {
			if tpls, err := s.store.ListPhoneTemplates(); err == nil {
				for _, t := range tpls {
					if strings.EqualFold(t.Vendor, vendor) && strings.EqualFold(t.Model, model) {
						tmplID = t.ID
						vendor = t.Vendor
						model = t.Model
						break
					}
				}
			}
		}
		if _, err := s.store.CreateProvisionedPhone(store.ProvisionedPhone{
			MAC:         r.FormValue("mac"),
			Vendor:      vendor,
			Model:       model,
			ExtensionID: extID,
			TemplateID:  tmplID,
			BLFKeysJSON: r.FormValue("blf_keys_json"),
		}); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleDeleteProvisionedPhone(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
			_ = s.store.DeleteProvisionedPhone(id)
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreatePhoneTemplate(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		_, _ = s.store.CreatePhoneTemplate(store.PhoneTemplate{
			Name:       r.FormValue("name"),
			Vendor:     r.FormValue("vendor"),
			Model:      r.FormValue("model"),
			ConfigBody: r.FormValue("config_body"),
		})
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleUpdatePhoneTemplate(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		if id > 0 {
			if err := s.store.UpdatePhoneTemplate(store.PhoneTemplate{
				ID:         id,
				Name:       r.FormValue("name"),
				Vendor:     r.FormValue("vendor"),
				Model:      r.FormValue("model"),
				ConfigBody: r.FormValue("config_body"),
			}); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateEmailTemplate(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		_, _ = s.store.CreateEmailTemplate(store.EmailTemplate{
			Name:      r.FormValue("name"),
			EventType: r.FormValue("event_type"),
			Subject:   r.FormValue("subject"),
			Body:      r.FormValue("body"),
		})
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleUpdateEmailTemplate(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		if id > 0 {
			if err := s.store.UpdateEmailTemplate(store.EmailTemplate{
				ID:        id,
				Name:      r.FormValue("name"),
				EventType: r.FormValue("event_type"),
				Subject:   r.FormValue("subject"),
				Body:      r.FormValue("body"),
			}); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreatePhoneBookEntry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cur, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ownerExt := cur.Number
	if r.FormValue("scope") != "personal" {
		if !security.HasPermission(security.Role(cur.Role), security.PermManageUsers) {
			http.Error(w, "Forbidden: insufficient role permissions for company phonebook", http.StatusForbidden)
			return
		}
		ownerExt = ""
	}
	_, _ = s.store.CreatePhoneBookEntry(store.PhoneBookEntry{
		OwnerExt:     ownerExt,
		FirstName:    r.FormValue("first_name"),
		LastName:     r.FormValue("last_name"),
		Company:      r.FormValue("company"),
		Title:        r.FormValue("title"),
		Department:   r.FormValue("department"),
		PhoneNumber:  r.FormValue("phone_number"),
		MobileNumber: r.FormValue("mobile_number"),
		FaxNumber:    r.FormValue("fax_number"),
		Extension:    r.FormValue("extension"),
		Email:        r.FormValue("email"),
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleDeletePhoneBookEntry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cur, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil && id > 0 {
		entry, gErr := s.store.GetPhoneBookEntry(id)
		if gErr != nil {
			http.NotFound(w, r)
			return
		}
		isAdmin := security.HasPermission(security.Role(cur.Role), security.PermManageUsers)
		if entry.OwnerExt == "" && !isAdmin {
			http.Error(w, "Forbidden: cannot delete company phonebook entry", http.StatusForbidden)
			return
		}
		if entry.OwnerExt != "" && entry.OwnerExt != cur.Number && !isAdmin {
			http.Error(w, "Forbidden: cannot delete another user's contact", http.StatusForbidden)
			return
		}
		_ = s.store.DeletePhoneBookEntry(id)
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateIPRule(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if _, err := s.store.CreateIPRule(security.IPRule{
			CIDR:        r.FormValue("cidr"),
			Action:      r.FormValue("action"),
			Description: r.FormValue("description"),
		}); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleDeleteIPRule(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
			_ = s.store.DeleteIPRule(id)
			s.store.InsertAuditLog("admin", "delete_ip_rule", strconv.FormatInt(id, 10), "")
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleVoipTest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.tmpl.ExecuteTemplate(w, "voip_test.html", nil)
}

func (s *Server) handleRunBackup(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		localPath, err := s.store.BackupTo("backups")
		if err != nil {
			s.store.InsertEventLog("error", "backup", err.Error())
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		msg := "Local backup saved: " + localPath
		s3Client := s.getS3()
		if s3Client != nil && s3Client.Enabled() {
			key := "backups/" + filepath.Base(localPath)
			if err := s3Client.PutFile(context.Background(), key, localPath, "application/x-sqlite3"); err != nil {
				s.store.InsertEventLog("error", "backup", "S3 upload failed: "+err.Error())
			} else {
				msg = "Backup uploaded to S3: " + key
				if s.cfgPath != "" {
					_ = s3Client.PutFile(context.Background(), "backups/"+filepath.Base(s.cfgPath), s.cfgPath, "text/plain")
				}
			}
		}
		s.store.InsertEventLog("info", "backup", msg)
		s.store.InsertAuditLog("admin", "run_backup", localPath, msg)
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.cfgMu.Lock()
	cfg := s.cfg
	cfg.ExternalIP = strings.TrimSpace(r.FormValue("external_ip"))
	cfg.STUNServer = strings.TrimSpace(r.FormValue("stun_server"))
	cfg.SIPRealm = strings.TrimSpace(r.FormValue("sip_realm"))
	cfg.DefaultCountryCode = strings.TrimSpace(r.FormValue("default_country_code"))
	if raw := r.FormValue("codecs"); raw != "" {
		var list []string
		for _, p := range strings.Split(raw, ",") {
			if t := strings.TrimSpace(p); t != "" {
				list = append(list, t)
			}
		}
		if len(list) > 0 {
			cfg.Codecs = list
		}
	}
	if n, err := strconv.Atoi(r.FormValue("auth_rate_limit_per_min")); err == nil && n > 0 {
		cfg.AuthRateLimitPerMin = n
	}
	cfg.ACMEDomain = strings.TrimSpace(r.FormValue("acme_domain"))
	cfg.ACMEEmail = strings.TrimSpace(r.FormValue("acme_email"))
	cfg.S3Endpoint = strings.TrimSpace(r.FormValue("s3_endpoint"))
	cfg.S3Bucket = strings.TrimSpace(r.FormValue("s3_bucket"))
	cfg.S3Region = strings.TrimSpace(r.FormValue("s3_region"))
	cfg.S3AccessKey = strings.TrimSpace(r.FormValue("s3_access_key"))
	if sec := strings.TrimSpace(r.FormValue("s3_secret_key")); sec != "" {
		cfg.S3SecretKey = sec
	}
	s3Ready := cfg.S3Endpoint != "" && cfg.S3Bucket != "" && cfg.S3AccessKey != "" && cfg.S3SecretKey != ""
	cfg.RecordCalls = r.FormValue("record_calls") == "on" && s3Ready
	cfg.SMTPHost = strings.TrimSpace(r.FormValue("smtp_host"))
	if p, err := strconv.Atoi(r.FormValue("smtp_port")); err == nil && p > 0 {
		cfg.SMTPPort = p
	}
	cfg.SMTPUser = strings.TrimSpace(r.FormValue("smtp_user"))
	if sp := strings.TrimSpace(r.FormValue("smtp_pass")); sp != "" {
		cfg.SMTPPass = sp
	}
	cfg.SMTPFrom = strings.TrimSpace(r.FormValue("smtp_from"))
	cfg.STTURL = strings.TrimSpace(r.FormValue("stt_url"))
	if sk := strings.TrimSpace(r.FormValue("stt_api_key")); sk != "" {
		cfg.STTAPIKey = sk
	}
	cfg.STTModel = strings.TrimSpace(r.FormValue("stt_model"))

	if err := config.Save(s.cfgPath, cfg); err != nil {
		s.cfgMu.Unlock()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.cfg = cfg
	s.s3 = storage.NewS3Client(storage.S3Config{
		Endpoint:  cfg.S3Endpoint,
		Bucket:    cfg.S3Bucket,
		Region:    cfg.S3Region,
		AccessKey: cfg.S3AccessKey,
		SecretKey: cfg.S3SecretKey,
	})
	s.cfgMu.Unlock()

	if s.sip != nil {
		s.sip.UpdateConfig(cfg)
	}
	s.store.InsertAuditLog("admin", "save_settings", s.cfgPath, "updated sideband.toml")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) isS3Configured() bool {
	s3Client := s.getS3()
	return s3Client != nil && s3Client.Enabled()
}

func (s *Server) handleToggleRecording(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		want := r.FormValue("record_calls") == "on"
		if want && !s.isS3Configured() {
			s.cfgMu.Lock()
			s.cfg.RecordCalls = false
			s.cfgMu.Unlock()
			http.Error(w, "S3 storage must be configured in Settings before enabling call recording", http.StatusBadRequest)
			return
		}
		s.cfgMu.Lock()
		s.cfg.RecordCalls = want
		cfg := s.cfg
		s.cfgMu.Unlock()
		_ = config.Save(s.cfgPath, cfg)
		if s.sip != nil {
			s.sip.UpdateConfig(cfg)
		}
		s.store.InsertAuditLog("admin", "toggle_recording", strconv.FormatBool(cfg.RecordCalls), "")
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleAPIWallboard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.sip.Wallboard())
}

func (s *Server) handleAPIEvents(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 50
	}
	category := r.URL.Query().Get("category")
	q := r.URL.Query().Get("q")
	events, err := s.store.ListEventLogsFiltered(limit, category, q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(events)
}

func (s *Server) handleAPISetAgentState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ext := r.FormValue("extension")
	status := sip.AgentStatus(r.FormValue("status"))
	reason := r.FormValue("reason")
	s.sip.Tracker().SetAgentState(ext, status, reason)
	w.WriteHeader(http.StatusOK)
}

func (s *Server) serveAudioFromS3OrLocal(w http.ResponseWriter, r *http.Request, s3Key, filePath, downloadName string) bool {
	if s3Client := s.getS3(); s3Key != "" && s3Client != nil && s3Client.Enabled() {
		body, ct, cl, gErr := s3Client.GetObject(r.Context(), s3Key)
		if gErr != nil {
			http.Error(w, "failed to load audio from S3: "+gErr.Error(), http.StatusBadGateway)
			return true
		}
		defer body.Close()
		if ct == "" {
			ct = "audio/wav"
		}
		w.Header().Set("Content-Type", ct)
		if cl > 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(cl, 10))
		}
		if r.URL.Query().Get("download") == "1" {
			w.Header().Set("Content-Disposition", `attachment; filename="`+downloadName+`"`)
		}
		_, _ = io.Copy(w, body)
		return true
	}
	if filePath != "" {
		w.Header().Set("Content-Type", "audio/wav")
		if r.URL.Query().Get("download") == "1" {
			w.Header().Set("Content-Disposition", `attachment; filename="`+downloadName+`"`)
		}
		http.ServeFile(w, r, filePath)
		return true
	}
	return false
}

func (s *Server) handleRecordingAudio(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	recs, err := s.store.ListCallRecordings(100)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	for _, rec := range recs {
		if rec.ID == id && s.serveAudioFromS3OrLocal(w, r, rec.S3Key, rec.FilePath, "recording-"+strconv.FormatInt(rec.ID, 10)+".wav") {
			return
		}
	}
	http.NotFound(w, r)
}

func (s *Server) handleAPITeam(w http.ResponseWriter, r *http.Request) {
	exts, _ := s.store.ListExtensions()
	regs := s.sip.Registrar().AllBindings()
	regMap := make(map[string]bool)
	for _, b := range regs {
		regMap[b.Extension] = true
	}
	type teamMember struct {
		Number     string `json:"number"`
		Name       string `json:"name"`
		Presence   string `json:"presence"`
		Registered bool   `json:"registered"`
		Location   string `json:"location"`
		Email      string `json:"email"`
		Mobile     string `json:"mobile"`
		DID        string `json:"did"`
		Role       string `json:"role"`
	}
	out := make([]teamMember, 0, len(exts))
	for _, e := range exts {
		if !e.Enabled {
			continue
		}
		name := strings.TrimSpace(e.FirstName + " " + e.LastName)
		if name == "" {
			name = e.CallerID
		}
		pres := e.PresenceStatus
		if pres == "" {
			pres = "available"
		}
		out = append(out, teamMember{
			Number:     e.Number,
			Name:       name,
			Presence:   pres,
			Registered: regMap[e.Number],
			Location:   e.LocationName,
			Email:      e.Email,
			Mobile:     e.MobileNumber,
			DID:        e.AssignedDID,
			Role:       e.Role,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (s *Server) handleAPISetMyPresence(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ext, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if err := s.store.UpdateExtensionPresence(
		ext.Number,
		r.FormValue("presence_status"),
		r.FormValue("forward_no_answer"),
		r.FormValue("forward_busy"),
	); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleAPISetMySettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ext, ok := s.currentExtension(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	presence := r.FormValue("presence_status")
	if presence == "" {
		presence = ext.PresenceStatus
	}
	if r.Form.Has("first_name") {
		if err := s.store.UpdateMySettings(
			ext.Number,
			r.FormValue("first_name"),
			r.FormValue("last_name"),
			r.FormValue("email"),
			r.FormValue("mobile_number"),
			r.FormValue("outbound_cid"),
			presence,
			r.FormValue("forwarding_json"),
			r.FormValue("schedule_json"),
		); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if ext.VoicemailBoxID != nil {
			if box, bErr := s.store.GetVoicemailBox(*ext.VoicemailBoxID); bErr == nil {
				pin := strings.TrimSpace(r.FormValue("vm_pin"))
				if len(pin) >= 4 && len(pin) <= 8 {
					box.PIN = pin
				}
				if em := r.FormValue("vm_email_mode"); em != "" {
					box.EmailMode = em
				}
				if gm := r.FormValue("vm_greeting_mode"); gm != "" {
					box.GreetingMode = gm
				}
				box.GreetingPromptID = parseOptInt64(r.FormValue("vm_greeting_prompt_id"))
				box.TTSText = r.FormValue("vm_tts_text")
				_ = s.store.UpdateVoicemailBox(*box)
			}
		}
	} else {
		if err := s.store.UpdatePersonalSettings(
			ext.Number,
			r.FormValue("mobile_number"),
			presence,
			r.FormValue("forward_no_answer"),
			r.FormValue("forward_busy"),
			r.FormValue("vm_pin"),
		); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleVoicemailAudio(w http.ResponseWriter, r *http.Request) {
	ext, ok := s.currentExtension(r)
	if !ok || ext.VoicemailBoxID == nil {
		http.NotFound(w, r)
		return
	}
	id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	msgs, err := s.store.ListVoicemailMessages(*ext.VoicemailBoxID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	for _, m := range msgs {
		if m.ID == id && s.serveAudioFromS3OrLocal(w, r, m.S3Key, m.FilePath, "voicemail-"+strconv.FormatInt(m.ID, 10)+".wav") {
			return
		}
	}
	http.NotFound(w, r)
}

func (s *Server) handleDeleteVoicemailMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ext, ok := s.currentExtension(r)
	if !ok || ext.VoicemailBoxID == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
		_ = s.store.DeleteVoicemailMessage(id, *ext.VoicemailBoxID)
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleRunRetention(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		days, _ := strconv.Atoi(r.FormValue("retain_days"))
		if days <= 0 {
			days = 90
		}
		pruned, _ := s.store.PruneOldLogs(days)
		s.store.InsertAuditLog("admin", "run_retention", strconv.Itoa(days)+"d", "pruned rows="+strconv.FormatInt(pruned, 10))
		s.store.InsertEventLog("info", "retention", "Pruned "+strconv.FormatInt(pruned, 10)+" log rows older than "+strconv.Itoa(days)+" days")
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateCountryRule(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_, err := s.store.CreateCountryRule(store.CountryRuleRecord{
		CountryCode: r.FormValue("country_code"),
		Action:      r.FormValue("action"),
		Description: r.FormValue("description"),
		Enabled:     true,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleDeleteCountryRule(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
			_ = s.store.DeleteCountryRule(id)
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleBulkCountryRules(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload []struct {
		Code string `json:"code"`
		Name string `json:"name"`
	}
	raw := r.FormValue("allowed_json")
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &payload)
	}
	rules := make([]store.CountryRuleRecord, 0, len(payload))
	for _, p := range payload {
		rules = append(rules, store.CountryRuleRecord{
			CountryCode: p.Code,
			Action:      "allow",
			Description: p.Name,
			Enabled:     true,
		})
	}
	if err := s.store.ReplaceAllowedCountryRules(rules); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.store.InsertAuditLog("admin", "update_country_rules", strconv.Itoa(len(rules))+" allowed", "")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateCIDBlacklist(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, err := s.store.CreateCIDBlacklist(r.FormValue("pattern"), r.FormValue("reason")); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleDeleteCIDBlacklist(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
			_ = s.store.DeleteCIDBlacklist(id)
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateInboundCIDRule(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_, err := s.store.CreateInboundCIDRule(store.InboundCIDRule{
		Name:            r.FormValue("name"),
		CIDPattern:      r.FormValue("cid_pattern"),
		DIDPattern:      r.FormValue("did_pattern"),
		DestinationType: r.FormValue("destination_type"),
		DestinationID:   r.FormValue("destination_id"),
		Priority:        100,
		Enabled:         true,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleDeleteInboundCIDRule(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
			_ = s.store.DeleteInboundCIDRule(id)
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateDepartment(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var locID *int64
		if v, err := strconv.ParseInt(r.FormValue("location_id"), 10, 64); err == nil && v > 0 {
			locID = &v
		}
		_, _ = s.store.CreateDepartment(store.Department{
			Name:       r.FormValue("name"),
			LocationID: locID,
		})
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func parseIVROptionsFromForm(r *http.Request) string {
	opts := make(map[string]store.IVROption)
	for i := 0; i <= 9; i++ {
		k := strconv.Itoa(i)
		dt := strings.TrimSpace(r.FormValue("opt_type_" + k))
		di := strings.TrimSpace(r.FormValue("opt_id_" + k))
		if dt != "" && (di != "" || dt == "hangup") {
			opts[k] = store.IVROption{DestType: dt, DestID: di}
		}
	}
	b, _ := json.Marshal(opts)
	return string(b)
}

func parseOptInt64(s string) *int64 {
	if v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil && v > 0 {
		return &v
	}
	return nil
}

func (s *Server) handleUpdateVoicemail(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		_ = s.store.UpdateVoicemailBox(store.VoicemailBox{
			ID:      id,
			Name:    r.FormValue("name"),
			PIN:     r.FormValue("pin"),
			EmailTo: r.FormValue("email_to"),
			TTSText: r.FormValue("tts_text"),
		})
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleUpdateLocation(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		if err := s.store.UpdateLocation(store.Location{
			ID:               id,
			Name:             r.FormValue("name"),
			SiteCode:         r.FormValue("site_code"),
			Timezone:         r.FormValue("timezone"),
			DefaultCallerID:  r.FormValue("default_caller_id"),
			EmergencyCID:     r.FormValue("emergency_cid"),
			ReceptionistType: strings.TrimSpace(r.FormValue("receptionist_type")),
			ReceptionistID:   strings.TrimSpace(r.FormValue("receptionist_id")),
			AssignedDIDs:     r.FormValue("assigned_dids"),
			ScheduleJSON:     r.FormValue("schedule_json"),
			HolidaysJSON:     r.FormValue("holidays_json"),
			RoutingJSON:      r.FormValue("routing_json"),
		}); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if r.Form.Has("assigned_dids") {
			_ = s.store.SetTargetDIDs("location", strconv.FormatInt(id, 10), r.FormValue("assigned_dids"))
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateRingGroup(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		timeout, _ := strconv.Atoi(r.FormValue("ring_timeout_sec"))
		if _, err := s.store.CreateRingGroup(store.RingGroup{
			Number:         r.FormValue("number"),
			Name:           r.FormValue("name"),
			Strategy:       r.FormValue("strategy"),
			Members:        r.FormValue("members"),
			RingTimeoutSec: timeout,
			OverflowType:   "voicemail",
			OverflowID:     r.FormValue("overflow_id"),
			PromptID:       parseOptInt64(r.FormValue("prompt_id")),
			TTSText:        r.FormValue("tts_text"),
		}); err == nil && r.Form.Has("assigned_dids") {
			_ = s.store.SetTargetDIDs("ring_group", r.FormValue("number"), r.FormValue("assigned_dids"))
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleUpdateRingGroup(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		timeout, _ := strconv.Atoi(r.FormValue("ring_timeout_sec"))
		if err := s.store.UpdateRingGroup(store.RingGroup{
			ID:             id,
			Number:         r.FormValue("number"),
			Name:           r.FormValue("name"),
			Strategy:       r.FormValue("strategy"),
			Members:        r.FormValue("members"),
			RingTimeoutSec: timeout,
			OverflowType:   "voicemail",
			OverflowID:     r.FormValue("overflow_id"),
			PromptID:       parseOptInt64(r.FormValue("prompt_id")),
			TTSText:        r.FormValue("tts_text"),
		}); err == nil && r.Form.Has("assigned_dids") {
			_ = s.store.SetTargetDIDs("ring_group", r.FormValue("number"), r.FormValue("assigned_dids"))
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateIVR(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		timeout, _ := strconv.Atoi(r.FormValue("timeout_sec"))
		if _, err := s.store.CreateIVR(store.IVR{
			Number:          r.FormValue("number"),
			Name:            r.FormValue("name"),
			PromptID:        parseOptInt64(r.FormValue("prompt_id")),
			TTSText:         r.FormValue("tts_text"),
			TimeoutSec:      timeout,
			OptionsJSON:     parseIVROptionsFromForm(r),
			TimeoutDestType: "voicemail",
			TimeoutDestID:   r.FormValue("timeout_dest_id"),
		}); err == nil && r.Form.Has("assigned_dids") {
			_ = s.store.SetTargetDIDs("ivr", r.FormValue("number"), r.FormValue("assigned_dids"))
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleUpdateIVR(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		timeout, _ := strconv.Atoi(r.FormValue("timeout_sec"))
		if err := s.store.UpdateIVR(store.IVR{
			ID:              id,
			Number:          r.FormValue("number"),
			Name:            r.FormValue("name"),
			PromptID:        parseOptInt64(r.FormValue("prompt_id")),
			TTSText:         r.FormValue("tts_text"),
			TimeoutSec:      timeout,
			OptionsJSON:     parseIVROptionsFromForm(r),
			TimeoutDestType: "voicemail",
			TimeoutDestID:   r.FormValue("timeout_dest_id"),
		}); err == nil && r.Form.Has("assigned_dids") {
			_ = s.store.SetTargetDIDs("ivr", r.FormValue("number"), r.FormValue("assigned_dids"))
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateCallQueue(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		maxWait, _ := strconv.Atoi(r.FormValue("max_wait_sec"))
		if _, err := s.store.CreateCallQueue(store.CallQueue{
			Number:       r.FormValue("number"),
			Name:         r.FormValue("name"),
			Strategy:     r.FormValue("strategy"),
			MOHPromptID:  parseOptInt64(r.FormValue("moh_prompt_id")),
			TTSText:      r.FormValue("tts_text"),
			Agents:       r.FormValue("agents"),
			MaxWaitSec:   maxWait,
			OverflowType: "voicemail",
			OverflowID:   r.FormValue("overflow_id"),
			RecordCalls:  r.FormValue("record_calls") == "on" || r.FormValue("record_calls") == "1",
		}); err == nil && r.Form.Has("assigned_dids") {
			_ = s.store.SetTargetDIDs("queue", r.FormValue("number"), r.FormValue("assigned_dids"))
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleUpdateCallQueue(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		maxWait, _ := strconv.Atoi(r.FormValue("max_wait_sec"))
		if err := s.store.UpdateCallQueue(store.CallQueue{
			ID:           id,
			Number:       r.FormValue("number"),
			Name:         r.FormValue("name"),
			Strategy:     r.FormValue("strategy"),
			MOHPromptID:  parseOptInt64(r.FormValue("moh_prompt_id")),
			TTSText:      r.FormValue("tts_text"),
			Agents:       r.FormValue("agents"),
			MaxWaitSec:   maxWait,
			OverflowType: "voicemail",
			OverflowID:   r.FormValue("overflow_id"),
			RecordCalls:  r.FormValue("record_calls") == "on" || r.FormValue("record_calls") == "1",
		}); err == nil && r.Form.Has("assigned_dids") {
			_ = s.store.SetTargetDIDs("queue", r.FormValue("number"), r.FormValue("assigned_dids"))
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateConferenceRoom(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if _, err := s.store.CreateConferenceRoom(r.FormValue("number"), r.FormValue("name")); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if r.Form.Has("assigned_dids") {
			_ = s.store.SetTargetDIDs("conference", r.FormValue("number"), r.FormValue("assigned_dids"))
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleUpdateConferenceRoom(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		if err := s.store.UpdateConferenceRoom(id, r.FormValue("number"), r.FormValue("name")); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if r.Form.Has("assigned_dids") {
			_ = s.store.SetTargetDIDs("conference", r.FormValue("number"), r.FormValue("assigned_dids"))
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleRotateConferencePIN(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
			_ = s.store.ForceRotateConferencePIN(id)
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleDeleteRingGroup(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
			_ = s.store.DeleteRingGroup(id)
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleDeleteCallQueue(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
			_ = s.store.DeleteCallQueue(id)
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleDeleteConferenceRoom(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
			_ = s.store.DeleteConferenceRoom(id)
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

type assignmentRef struct {
	Category string `json:"category"`
	Label    string `json:"label"`
}

// buildAssignmentsJSON computes a read-only reverse-lookup map of where each
// extension, ring_group, queue, and ivr is referenced across locations, DIDs,
// groups, queues, IVRs, and inbound CID rules.
func buildAssignmentsJSON(
	exts []store.Extension,
	locs []store.Location,
	dids []store.DID,
	rgs []store.RingGroup,
	queues []store.CallQueue,
	ivrs []store.IVR,
	cidRules []store.InboundCIDRule,
) template.JS {
	out := map[string]map[string][]assignmentRef{
		"extension":  {},
		"ring_group": {},
		"queue":      {},
		"ivr":        {},
	}
	add := func(kind, key, category, label string) {
		key = strings.TrimSpace(key)
		if key == "" {
			return
		}
		m, ok := out[kind]
		if !ok {
			return
		}
		m[key] = append(m[key], assignmentRef{Category: category, Label: label})
	}

	// Extension primary location
	for _, e := range exts {
		if e.LocationName != "" {
			add("extension", e.Number, "Primary Location", e.LocationName)
		}
	}

	// Ring Group & Call Queue memberships
	rgMembers := make(map[string][]string, len(rgs))
	rgNames := make(map[string]string, len(rgs))
	for _, rg := range rgs {
		rgNames[rg.Number] = rg.Name
		for _, m := range strings.Split(rg.Members, ",") {
			m = strings.TrimSpace(m)
			if m != "" {
				rgMembers[rg.Number] = append(rgMembers[rg.Number], m)
				add("extension", m, "Ring Group", fmt.Sprintf("%s (%s)", rg.Number, rg.Name))
			}
		}
	}
	qAgents := make(map[string][]string, len(queues))
	qNames := make(map[string]string, len(queues))
	for _, q := range queues {
		qNames[q.Number] = q.Name
		for _, a := range strings.Split(q.Agents, ",") {
			a = strings.TrimSpace(a)
			if a != "" {
				qAgents[q.Number] = append(qAgents[q.Number], a)
				add("extension", a, "Call Queue", fmt.Sprintf("%s (%s)", q.Number, q.Name))
			}
		}
	}

	// Location Receptionist + Schedule Destinations
	for _, loc := range locs {
		locLabel := fmt.Sprintf("%s (Site %s)", loc.Name, loc.SiteCode)
		if loc.ReceptionistType != "" && loc.ReceptionistID != "" {
			add(loc.ReceptionistType, loc.ReceptionistID, "Location Receptionist", locLabel)
			if loc.ReceptionistType == "ring_group" {
				for _, m := range rgMembers[loc.ReceptionistID] {
					add("extension", m, "Receptionist Coverage", fmt.Sprintf("%s via RG %s (%s)", loc.Name, loc.ReceptionistID, rgNames[loc.ReceptionistID]))
				}
			} else if loc.ReceptionistType == "queue" {
				for _, a := range qAgents[loc.ReceptionistID] {
					add("extension", a, "Receptionist Coverage", fmt.Sprintf("%s via Queue %s (%s)", loc.Name, loc.ReceptionistID, qNames[loc.ReceptionistID]))
				}
			}
		}
		if strings.TrimSpace(loc.RoutingJSON) != "" {
			var rcfg store.LocationRoutingConfig
			if json.Unmarshal([]byte(loc.RoutingJSON), &rcfg) == nil {
				for _, st := range []struct {
					name string
					dc   store.LocationDestConfig
				}{
					{"Open", rcfg.Open},
					{"Closed", rcfg.Closed},
					{"Break", rcfg.Break},
					{"Holiday", rcfg.Holiday},
				} {
					if st.dc.DestType != "" && st.dc.DestID != "" {
						add(st.dc.DestType, st.dc.DestID, "Location Routing", fmt.Sprintf("%s (%s)", loc.Name, st.name))
					}
				}
			}
		}
	}

	// DIDs
	for _, d := range dids {
		if d.TargetType != "" && d.TargetID != "" {
			lbl := d.Number
			if d.Label != "" {
				lbl += " (" + d.Label + ")"
			}
			add(d.TargetType, d.TargetID, "DID", lbl)
		}
	}

	// IVR DTMF options
	for _, ivr := range ivrs {
		var opts map[string]store.IVROption
		if strings.TrimSpace(ivr.OptionsJSON) != "" && json.Unmarshal([]byte(ivr.OptionsJSON), &opts) == nil {
			for digit, opt := range opts {
				if opt.DestType != "" && opt.DestID != "" {
					add(opt.DestType, opt.DestID, "IVR Option", fmt.Sprintf("IVR %s (%s) — Press %s", ivr.Number, ivr.Name, digit))
				}
			}
		}
	}

	// Inbound CID Rules
	for _, r := range cidRules {
		if r.DestinationType != "" && r.DestinationID != "" {
			add(r.DestinationType, r.DestinationID, "Inbound CID Rule", fmt.Sprintf("%s (%s)", r.Name, r.CIDPattern))
		}
	}

	b, err := json.Marshal(out)
	if err != nil {
		return template.JS(`{"extension":{},"ring_group":{},"queue":{},"ivr":{}}`)
	}
	return template.JS(b)
}
