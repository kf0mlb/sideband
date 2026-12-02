package web

import (
	"embed"
	"encoding/json"
	"html/template"
	"net/http"
	"strconv"

	"sideband/internal/sip"
	"sideband/internal/store"
	"sideband/internal/webrtc"
)

//go:embed templates/*.html
var templateFS embed.FS

// Server serves the Admin Console, JSON API, and Browser WebRTC Softphone.
type Server struct {
	store *store.Store
	sip   *sip.Server
	hub   *webrtc.Hub
	tmpl  *template.Template
}

// NewServer creates the embedded HTTP server.
func NewServer(st *store.Store, sipSrv *sip.Server, hub *webrtc.Hub) (*Server, error) {
	tmpl, err := template.ParseFS(templateFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	return &Server{
		store: st,
		sip:   sipSrv,
		hub:   hub,
		tmpl:  tmpl,
	}, nil
}

// Handler returns the configured http.Handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/", s.handleAdmin)
	mux.HandleFunc("/phone", s.handlePhone)
	mux.HandleFunc("/ws/phone", s.hub.HandleWS)

	// HTMX / Form actions
	mux.HandleFunc("/extensions/create", s.handleCreateExtension)
	mux.HandleFunc("/extensions/locations", s.handleSetExtensionLocations)
	mux.HandleFunc("/extensions/delete", s.handleDeleteExtension)
	mux.HandleFunc("/trunks/create", s.handleCreateTrunk)
	mux.HandleFunc("/trunks/delete", s.handleDeleteTrunk)
	mux.HandleFunc("/routes/inbound/create", s.handleCreateInboundRoute)
	mux.HandleFunc("/routes/outbound/create", s.handleCreateOutboundRoute)
	mux.HandleFunc("/routes/country/create", s.handleCreateCountryRule)
	mux.HandleFunc("/routes/country/delete", s.handleDeleteCountryRule)
	mux.HandleFunc("/cid/blacklist/create", s.handleCreateCIDBlacklist)
	mux.HandleFunc("/cid/blacklist/delete", s.handleDeleteCIDBlacklist)
	mux.HandleFunc("/cid/rules/create", s.handleCreateInboundCIDRule)
	mux.HandleFunc("/cid/rules/delete", s.handleDeleteInboundCIDRule)
	mux.HandleFunc("/voicemail/create", s.handleCreateVoicemail)
	mux.HandleFunc("/locations/create", s.handleCreateLocation)
	mux.HandleFunc("/departments/create", s.handleCreateDepartment)
	mux.HandleFunc("/ringgroups/create", s.handleCreateRingGroup)
	mux.HandleFunc("/ivrs/create", s.handleCreateIVR)
	mux.HandleFunc("/queues/create", s.handleCreateCallQueue)
	mux.HandleFunc("/conferences/create", s.handleCreateConferenceRoom)
	mux.HandleFunc("/conferences/rotate", s.handleRotateConferencePIN)

	// JSON status endpoints
	mux.HandleFunc("/api/status", s.handleAPIStatus)
	mux.HandleFunc("/api/parked", s.handleAPIParked)
	mux.HandleFunc("/api/parked/pickup", s.handleAPIParkedPickup)

	return mux
}

func (s *Server) handleAdmin(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	exts, _ := s.store.ListExtensions()
	locs, _ := s.store.ListLocations()
	vms, _ := s.store.ListVoicemailBoxes()
	trunks, _ := s.store.ListTrunks()
	inRoutes, _ := s.store.ListInboundRoutes()
	outRoutes, _ := s.store.ListOutboundRoutes()
	countryRules, _ := s.store.ListCountryRules()
	cidBlacklist, _ := s.store.ListCIDBlacklist()
	cidRules, _ := s.store.ListInboundCIDRules()
	depts, _ := s.store.ListDepartments()
	ringGroups, _ := s.store.ListRingGroups()
	ivrs, _ := s.store.ListIVRs()
	queues, _ := s.store.ListCallQueues()
	confRooms, _ := s.store.ListConferenceRooms()
	cdrs, _ := s.store.ListRecentCDRs(25)

	data := map[string]any{
		"Extensions":      exts,
		"Locations":       locs,
		"VoicemailBoxes":  vms,
		"Trunks":          trunks,
		"InboundRoutes":   inRoutes,
		"OutboundRoutes":  outRoutes,
		"CountryRules":    countryRules,
		"CIDBlacklist":    cidBlacklist,
		"InboundCIDRules": cidRules,
		"Departments":     depts,
		"RingGroups":      ringGroups,
		"IVRs":            ivrs,
		"CallQueues":      queues,
		"ConferenceRooms": confRooms,
		"CDRs":            cdrs,
		"Registrations":  s.sip.Registrar().AllBindings(),
		"ActiveCalls":    s.sip.ActiveCallsSnapshot(),
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.tmpl.ExecuteTemplate(w, "index.html", data)
}

func (s *Server) handlePhone(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.tmpl.ExecuteTemplate(w, "phone.html", nil)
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
	var locID, vmID *int64
	if v, err := strconv.ParseInt(r.FormValue("location_id"), 10, 64); err == nil && v > 0 {
		locID = &v
	}
	if v, err := strconv.ParseInt(r.FormValue("voicemail_box_id"), 10, 64); err == nil && v > 0 {
		vmID = &v
	}
	_, err := s.store.CreateExtension(store.Extension{
		Number:         r.FormValue("number"),
		SIPSecret:      r.FormValue("sip_secret"),
		CallerID:       r.FormValue("caller_id"),
		LocationID:     locID,
		VoicemailBoxID: vmID,
		MaxContacts:    5,
		Enabled:        true,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleDeleteExtension(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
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
		Name:         r.FormValue("name"),
		Host:         r.FormValue("host"),
		Port:         port,
		Transport:    r.FormValue("transport"),
		Username:     r.FormValue("username"),
		Password:     r.FormValue("password"),
		FromDomain:   r.FormValue("from_domain"),
		Codecs:       r.FormValue("codecs"),
		IsSBCGateway: r.FormValue("is_sbc_gateway") == "on",
		Enabled:      true,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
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
	_, err := s.store.CreateInboundRoute(store.InboundRoute{
		Name:            r.FormValue("name"),
		DIDPattern:      r.FormValue("did_pattern"),
		DestinationType: "extension",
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

func (s *Server) handleCreateOutboundRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	trunkID, _ := strconv.ParseInt(r.FormValue("trunk_id"), 10, 64)
	strip, _ := strconv.Atoi(r.FormValue("strip_digits"))
	_, err := s.store.CreateOutboundRoute(store.OutboundRoute{
		Name:        r.FormValue("name"),
		Pattern:     r.FormValue("pattern"),
		TrunkID:     trunkID,
		StripDigits: strip,
		Prepend:     r.FormValue("prepend"),
		Priority:    100,
		Enabled:     true,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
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
		Name:            r.FormValue("name"),
		SiteCode:        r.FormValue("site_code"),
		Timezone:        r.FormValue("timezone"),
		DefaultCallerID: r.FormValue("default_caller_id"),
		EmergencyCID:    r.FormValue("emergency_cid"),
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleSetExtensionLocations(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		extID, _ := strconv.ParseInt(r.FormValue("extension_id"), 10, 64)
		var locIDs []int64
		for _, v := range r.Form["location_ids"] {
			if id, err := strconv.ParseInt(v, 10, 64); err == nil && id > 0 {
				locIDs = append(locIDs, id)
			}
		}
		if extID > 0 {
			_ = s.store.SetExtensionLocations(extID, locIDs)
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleAPIParked(w http.ResponseWriter, r *http.Request) {
	ext := r.URL.Query().Get("ext")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.sip.ListParkedCallsForExtension(ext))
}

func (s *Server) handleAPIParkedPickup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ext := r.FormValue("ext")
	key := r.FormValue("key")
	if err := s.sip.PickupParkedToExtension(ext, key); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusOK)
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

func (s *Server) handleCreateRingGroup(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		timeout, _ := strconv.Atoi(r.FormValue("ring_timeout_sec"))
		_, _ = s.store.CreateRingGroup(store.RingGroup{
			Number:         r.FormValue("number"),
			Name:           r.FormValue("name"),
			Strategy:       r.FormValue("strategy"),
			Members:        r.FormValue("members"),
			RingTimeoutSec: timeout,
			OverflowType:   "voicemail",
			OverflowID:     r.FormValue("overflow_id"),
		})
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateIVR(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		timeout, _ := strconv.Atoi(r.FormValue("timeout_sec"))
		_, _ = s.store.CreateIVR(store.IVR{
			Number:          r.FormValue("number"),
			Name:            r.FormValue("name"),
			TimeoutSec:      timeout,
			OptionsJSON:     r.FormValue("options_json"),
			TimeoutDestType: "voicemail",
			TimeoutDestID:   r.FormValue("timeout_dest_id"),
		})
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateCallQueue(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		maxWait, _ := strconv.Atoi(r.FormValue("max_wait_sec"))
		_, _ = s.store.CreateCallQueue(store.CallQueue{
			Number:       r.FormValue("number"),
			Name:         r.FormValue("name"),
			Strategy:     r.FormValue("strategy"),
			Agents:       r.FormValue("agents"),
			MaxWaitSec:   maxWait,
			OverflowType: "voicemail",
			OverflowID:   r.FormValue("overflow_id"),
		})
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleCreateConferenceRoom(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if _, err := s.store.CreateConferenceRoom(r.FormValue("number"), r.FormValue("name")); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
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
