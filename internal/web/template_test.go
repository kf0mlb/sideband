package web

import (
	"bytes"
	"html/template"
	"testing"
	"time"

	"sideband/internal/config"
	"sideband/internal/security"
	"sideband/internal/store"
)

func TestIndexTemplateRendersFullHTML(t *testing.T) {
	tmpl, err := template.ParseFS(templateFS, "templates/*.html")
	if err != nil {
		t.Fatalf("parse templates: %v", err)
	}
	curUser := &store.Extension{
		Number:         "1001",
		FirstName:      "System",
		LastName:       "Owner",
		Role:           string(security.RoleSystemOwner),
		PresenceStatus: "available",
	}
	data := map[string]any{
		"CurrentUser":  curUser,
		"CurrentRole":  string(security.RoleSystemOwner),
		"DefaultTab":   "team",
		"AllRoles":     security.AllRoles(),
		"MyCalls":      []store.CDR{{FromNumber: "1001", ToNumber: "1002", Direction: "outbound", Disposition: "answered", StartedAt: time.Now()}},
		"MyDIDs":       []store.DID{},
		"MyVoicemails": []store.VoicemailMessage{},
		"MyVMBox":      (*store.VoicemailBox)(nil),
		"MyVMPIN":      "1234",
		"SpeedDials":   []store.SpeedDial{},
		"Can": map[string]bool{
			"CallOps":        true,
			"WhisperBarge":   true,
			"ViewReports":    true,
			"ManageRouting":  true,
			"ManageUsers":    true,
			"ManageTrunks":   true,
			"ManageSecurity": true,
			"ManageSettings": true,
		},
		"Extensions":        []store.Extension{*curUser},
		"Locations":         []store.Location{},
		"NextSiteCode":      "02",
		"VoicemailBoxes":    []store.VoicemailBox{},
		"Trunks":            []store.Trunk{},
		"DIDs":              []store.DID{},
		"AudioPrompts":      []store.AudioPrompt{},
		"InboundRoutes":     []store.InboundRoute{},
		"OutboundRoutes":    []store.OutboundRoute{},
		"CountryRules":      nil,
		"CIDBlacklist":      []store.CIDBlacklistEntry{},
		"InboundCIDRules":   []store.InboundCIDRule{},
		"Departments":       []store.Department{},
		"RingGroups":        []store.RingGroup{},
		"IVRs":              []store.IVR{},
		"CallQueues":        []store.CallQueue{},
		"ConferenceRooms":   []store.ConferenceRoom{},
		"ProvisionedPhones": []store.ProvisionedPhone{},
		"PhoneTemplates":    []store.PhoneTemplate{},
		"EmailTemplates":    []store.EmailTemplate{},
		"PhoneBook":         []store.PhoneBookEntry{},
		"IPRules":           []security.IPRule{},
		"Stats":             store.CallStats{},
		"AuditLogs":         []store.AuditLog{},
		"EventLogs":         []store.EventLog{},
		"Recordings":        []store.CallRecording{},
		"S3Enabled":         false,
		"Config":            config.Default(),
		"ConfigPath":        "sideband.toml",
		"CodecsCSV":         "PCMU,PCMA",
		"TrunkPresets":      nil,
		"CDRs":              []store.CDR{},
		"Registrations":     []struct{}{},
		"ActiveCalls":       []struct{}{},
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "index.html", data); err != nil {
		t.Fatalf("execute index.html: %v", err)
	}
	if !bytes.Contains(buf.Bytes(), []byte("id=\"softphoneFrame\"")) {
		t.Fatalf("rendered HTML missing softphoneFrame")
	}
	if !bytes.Contains(buf.Bytes(), []byte("</html>")) {
		t.Fatalf("rendered HTML truncated before </html>")
	}
}
