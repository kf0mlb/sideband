package store

import (
	"fmt"
	"strings"
)

const defaultYealinkT54WTemplate = `#!version:1.0.0.1
# Sideband PBX Auto-Provisioning for {{.Vendor}} {{.Model}} ({{.MAC}})

account.1.enable = 1
account.1.label = {{.CallerID}} ({{.Extension}})
account.1.display_name = {{.CallerID}}
account.1.auth_name = {{.Extension}}
account.1.user_name = {{.Extension}}
account.1.password = {{.SIPSecret}}
account.1.sip_server.1.address = {{.SIPServer}}
account.1.sip_server.1.port = {{.SIPPort}}
account.1.sip_server.1.transport_type = {{.TransportCode}}
account.1.nat.nat_traversal = 1
account.1.nat.rport = 1

# Company Phone Book (Yealink Remote Directory)
remote_phonebook.data.1.url = {{.DirectoryURL}}
remote_phonebook.data.1.name = Company Directory
{{if .WallpaperURL}}
# Phone Wallpaper
wallpaper_upload.url = {{.WallpaperURL}}
phone_setting.backgrounds = Config:wallpaper.jpg
{{end}}

# DSS / BLF Keys
{{range .BLFKeys}}linekey.{{.Key}}.type = {{if eq .Type "line"}}15{{else if eq .Type "speeddial"}}13{{else if eq .Type "intercom"}}13{{else if eq .Type "park"}}10{{else}}16{{end}}
linekey.{{.Key}}.line = 1
{{if ne .Type "line"}}linekey.{{.Key}}.value = {{.Value}}
{{end}}linekey.{{.Key}}.label = {{.Label}}
{{end}}`

const defaultPolyTemplate = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<!-- Sideband PBX Auto-Provisioning for {{.Vendor}} {{.Model}} ({{.MAC}}) -->
<polycomConfig>
  <reg reg.1.displayName="{{.CallerID}}"
       reg.1.address="{{.Extension}}"
       reg.1.label="{{.CallerID}} ({{.Extension}})"
       reg.1.auth.userId="{{.Extension}}"
       reg.1.auth.password="{{.SIPSecret}}"
       reg.1.server.1.address="{{.SIPServer}}"
       reg.1.server.1.port="{{.SIPPort}}"
       reg.1.server.1.transport="{{if eq .TransportCode 2}}TLS{{else if eq .TransportCode 1}}TCPOnly{{else}}UDPOnly{{end}}" />
</polycomConfig>`

const defaultGrandstreamTemplate = `<?xml version="1.0" encoding="UTF-8" ?>
<!-- Sideband PBX Auto-Provisioning for {{.Vendor}} {{.Model}} ({{.MAC}}) -->
<gs_provision version="1">
  <mac>{{.MAC}}</mac>
  <config version="1">
    <P271>1</P271>
    <P270>{{.CallerID}} ({{.Extension}})</P270>
    <P47>{{.SIPServer}}:{{.SIPPort}}</P47>
    <P35>{{.Extension}}</P35>
    <P36>{{.Extension}}</P36>
    <P34>{{.SIPSecret}}</P34>
    <P3>{{.CallerID}}</P3>
    <P130>{{.TransportCode}}</P130>
  </config>
</gs_provision>`

const defaultCiscoMPPTemplate = `<?xml version="1.0" encoding="UTF-8"?>
<!-- Sideband PBX Auto-Provisioning for {{.Vendor}} {{.Model}} ({{.MAC}}) -->
<flat-profile>
  <Line_Enable_1_>Yes</Line_Enable_1_>
  <Proxy_1_>{{.SIPServer}}:{{.SIPPort}}</Proxy_1_>
  <Display_Name_1_>{{.CallerID}}</Display_Name_1_>
  <User_ID_1_>{{.Extension}}</User_ID_1_>
  <Password_1_>{{.SIPSecret}}</Password_1_>
  <Auth_ID_1_>{{.Extension}}</Auth_ID_1_>
  <SIP_Transport_1_>{{if eq .TransportCode 2}}TLS{{else if eq .TransportCode 1}}TCP{{else}}UDP{{end}}</SIP_Transport_1_>
</flat-profile>`

const defaultSnomTemplate = `<?xml version="1.0" encoding="utf-8"?>
<!-- Sideband PBX Auto-Provisioning for {{.Vendor}} {{.Model}} ({{.MAC}}) -->
<settings>
  <phone-settings>
    <user_active idx="1" perm="RW">on</user_active>
    <user_realname idx="1" perm="RW">{{.CallerID}}</user_realname>
    <user_name idx="1" perm="RW">{{.Extension}}</user_name>
    <user_pname idx="1" perm="RW">{{.Extension}}</user_pname>
    <user_pass idx="1" perm="RW">{{.SIPSecret}}</user_pass>
    <user_host idx="1" perm="RW">{{.SIPServer}}:{{.SIPPort}}</user_host>
  </phone-settings>
</settings>`

const defaultFanvilTemplate = `<?xml version="1.0" encoding="UTF-8"?>
<!-- Sideband PBX Auto-Provisioning for {{.Vendor}} {{.Model}} ({{.MAC}}) -->
<sysConf>
  <Version>2.0000000000</Version>
  <sip>
    <line index="1">
      <PhoneNumber>{{.Extension}}</PhoneNumber>
      <DisplayName>{{.CallerID}}</DisplayName>
      <RegisterAddr>{{.SIPServer}}</RegisterAddr>
      <RegisterPort>{{.SIPPort}}</RegisterPort>
      <RegisterUser>{{.Extension}}</RegisterUser>
      <RegisterPswd>{{.SIPSecret}}</RegisterPswd>
      <EnableReg>1</EnableReg>
      <Transport>{{.TransportCode}}</Transport>
      <RPort>1</RPort>
      <KeepAliveType>1</KeepAliveType>
      <KeepAliveTime>30</KeepAliveTime>
    </line>
  </sip>
{{- if .BLFKeys}}
  <dsskey>
{{- range .BLFKeys}}
    <internal index="{{.Key}}">
{{- if eq .Type "line"}}
      <Type>2</Type>
      <Title>{{.Label}}</Title>
      <Line>1</Line>
{{- else}}
      <Type>1</Type>
      <SubType>{{if or (eq .Type "speeddial") (eq .Type "intercom")}}1{{else if eq .Type "park"}}4{{else}}2{{end}}</SubType>
      <Value>{{.Value}}</Value>
      <Title>{{.Label}}</Title>
      <Line>1</Line>
{{- end}}
    </internal>
{{- end}}
  </dsskey>
{{- end}}
{{- if .WallpaperURL}}
  <mmi>
    <BackgroundUrl>{{.WallpaperURL}}</BackgroundUrl>
  </mmi>
{{- end}}
</sysConf>`

func (s *Store) seedProvisioningDefaults() error {
	builtIns := []struct {
		name, vendor, model, body string
	}{
		{"Yealink T54W Default", "yealink", "T54W", defaultYealinkT54WTemplate},
		{"Yealink T46S Default", "yealink", "T46S", defaultYealinkT54WTemplate},
		{"Poly VVX / Edge Default", "poly", "VVX", defaultPolyTemplate},
		{"Grandstream GRP/GXP Default", "grandstream", "GRP261x", defaultGrandstreamTemplate},
		{"Cisco MPP 88xx Default", "cisco", "88xx-MPP", defaultCiscoMPPTemplate},
		{"Snom D7xx Default", "snom", "D7xx", defaultSnomTemplate},
		{"Fanvil X3U Default", "fanvil", "X3U", defaultFanvilTemplate},
		{"Fanvil X4U Default", "fanvil", "X4U", defaultFanvilTemplate},
	}
	for _, tpl := range builtIns {
		var count int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM phone_templates WHERE vendor = ? AND model = ?`, tpl.vendor, tpl.model).Scan(&count); err != nil {
			return err
		}
		if count == 0 {
			if _, err := s.db.Exec(`INSERT INTO phone_templates (name, vendor, model, config_body) VALUES (?, ?, ?, ?)`,
				tpl.name, tpl.vendor, tpl.model, tpl.body); err != nil {
				return err
			}
		}
	}
	// Upgrade legacy Fanvil skeleton (<Enable>1</Enable>) on existing DBs if unmodified.
	_, _ = s.db.Exec(`UPDATE phone_templates SET config_body = ? WHERE vendor = 'fanvil' AND config_body LIKE '%<Enable>1</Enable>%'`, defaultFanvilTemplate)

	var emailCount int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM email_templates`).Scan(&emailCount); err != nil {
		return err
	}
	if emailCount == 0 {
		_, err := s.db.Exec(`
			INSERT INTO email_templates (name, event_type, subject, body) VALUES
			('Voicemail Notification', 'voicemail', 'New Voicemail from {{.FromNumber}}', 'You received a {{.DurationSec}}s voicemail in {{.BoxName}} from {{.FromNumber}}.'),
			('Missed Call Alert', 'missed_call', 'Missed Call from {{.FromNumber}}', 'You missed a call from {{.FromNumber}} at {{.Timestamp}}.'),
			('System Alert', 'system_alert', '[Sideband PBX] {{.AlertTitle}}', '{{.AlertMessage}}')
		`)
		if err != nil {
			return err
		}
	}
	return nil
}

// NormalizeMAC strips colons/hyphens/spaces and lowercases a hardware MAC address.
func NormalizeMAC(raw string) string {
	r := strings.NewReplacer(":", "", "-", "", ".", "", " ", "")
	return strings.ToLower(strings.TrimSpace(r.Replace(raw)))
}

// ListPhoneTemplates returns all phone provisioning templates.
func (s *Store) ListPhoneTemplates() ([]PhoneTemplate, error) {
	rows, err := s.db.Query(`SELECT id, name, vendor, model, config_body FROM phone_templates ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PhoneTemplate
	for rows.Next() {
		var t PhoneTemplate
		if err := rows.Scan(&t.ID, &t.Name, &t.Vendor, &t.Model, &t.ConfigBody); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// CreatePhoneTemplate creates a new provisioning template.
func (s *Store) CreatePhoneTemplate(t PhoneTemplate) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO phone_templates (name, vendor, model, config_body) VALUES (?, ?, ?, ?)`,
		t.Name, t.Vendor, t.Model, t.ConfigBody)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdatePhoneTemplate updates an existing provisioning template.
func (s *Store) UpdatePhoneTemplate(t PhoneTemplate) error {
	_, err := s.db.Exec(`UPDATE phone_templates SET name = ?, vendor = ?, model = ?, config_body = ? WHERE id = ?`,
		t.Name, t.Vendor, t.Model, t.ConfigBody, t.ID)
	return err
}

// ListProvisionedPhones returns all provisioned hardware phones.
func (s *Store) ListProvisionedPhones() ([]ProvisionedPhone, error) {
	rows, err := s.db.Query(`
		SELECT p.id, p.mac, p.vendor, p.model, p.extension_id, p.template_id, p.blf_keys_json, p.created_at,
		       COALESCE(e.number, ''), COALESCE(t.name, '')
		FROM provisioned_phones p
		LEFT JOIN extensions e ON e.id = p.extension_id
		LEFT JOIN phone_templates t ON t.id = p.template_id
		ORDER BY p.mac ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProvisionedPhone
	for rows.Next() {
		var p ProvisionedPhone
		if err := rows.Scan(&p.ID, &p.MAC, &p.Vendor, &p.Model, &p.ExtensionID, &p.TemplateID, &p.BLFKeysJSON, &p.CreatedAt, &p.ExtNumber, &p.TemplateName); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetProvisionedPhoneByMAC looks up a provisioned phone, its extension, and its template.
func (s *Store) GetProvisionedPhoneByMAC(rawMAC string) (*ProvisionedPhone, *Extension, *PhoneTemplate, error) {
	mac := NormalizeMAC(rawMAC)
	var p ProvisionedPhone
	err := s.db.QueryRow(`
		SELECT id, mac, vendor, model, extension_id, template_id, blf_keys_json, created_at
		FROM provisioned_phones WHERE mac = ?`, mac).
		Scan(&p.ID, &p.MAC, &p.Vendor, &p.Model, &p.ExtensionID, &p.TemplateID, &p.BLFKeysJSON, &p.CreatedAt)
	if err != nil {
		return nil, nil, nil, err
	}

	var ext Extension
	var en int
	err = s.db.QueryRow(`
		SELECT id, number, user_id, location_id, sip_secret, caller_id, max_contacts, voicemail_box_id, blf_keys_json, enabled, created_at
		FROM extensions WHERE id = ?`, p.ExtensionID).
		Scan(&ext.ID, &ext.Number, &ext.UserID, &ext.LocationID, &ext.SIPSecret, &ext.CallerID, &ext.MaxContacts, &ext.VoicemailBoxID, &ext.BLFKeysJSON, &en, &ext.CreatedAt)
	if err != nil {
		return nil, nil, nil, err
	}
	ext.Enabled = en == 1

	var tmpl PhoneTemplate
	err = s.db.QueryRow(`SELECT id, name, vendor, model, config_body FROM phone_templates WHERE id = ?`, p.TemplateID).
		Scan(&tmpl.ID, &tmpl.Name, &tmpl.Vendor, &tmpl.Model, &tmpl.ConfigBody)
	if err != nil {
		return nil, nil, nil, err
	}
	return &p, &ext, &tmpl, nil
}

// CreateProvisionedPhone registers a hardware phone MAC to an extension and template.
func (s *Store) CreateProvisionedPhone(p ProvisionedPhone) (int64, error) {
	mac := NormalizeMAC(p.MAC)
	if len(mac) != 12 {
		return 0, fmt.Errorf("MAC address %q must be 12 hex characters", p.MAC)
	}
	if p.BLFKeysJSON == "" {
		p.BLFKeysJSON = "[]"
	}
	res, err := s.db.Exec(`INSERT INTO provisioned_phones (mac, vendor, model, extension_id, template_id, blf_keys_json) VALUES (?, ?, ?, ?, ?, ?)`,
		mac, p.Vendor, p.Model, p.ExtensionID, p.TemplateID, p.BLFKeysJSON)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// DeleteProvisionedPhone deletes a provisioned phone by ID.
func (s *Store) DeleteProvisionedPhone(id int64) error {
	_, err := s.db.Exec(`DELETE FROM provisioned_phones WHERE id = ?`, id)
	return err
}

// ListEmailTemplates returns all email notification templates.
func (s *Store) ListEmailTemplates() ([]EmailTemplate, error) {
	rows, err := s.db.Query(`SELECT id, name, event_type, subject, body FROM email_templates ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EmailTemplate
	for rows.Next() {
		var t EmailTemplate
		if err := rows.Scan(&t.ID, &t.Name, &t.EventType, &t.Subject, &t.Body); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// CreateEmailTemplate inserts an email template.
func (s *Store) CreateEmailTemplate(t EmailTemplate) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO email_templates (name, event_type, subject, body) VALUES (?, ?, ?, ?)`,
		t.Name, t.EventType, t.Subject, t.Body)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateEmailTemplate updates an existing email template.
func (s *Store) UpdateEmailTemplate(t EmailTemplate) error {
	_, err := s.db.Exec(`UPDATE email_templates SET name = ?, event_type = ?, subject = ?, body = ? WHERE id = ?`,
		t.Name, t.EventType, t.Subject, t.Body, t.ID)
	return err
}

// ListPhoneBookEntries returns all Company Phone Book contacts (owner_ext = ”).
func (s *Store) ListPhoneBookEntries() ([]PhoneBookEntry, error) {
	return s.ListPhoneBookForUser("")
}

// ListPhoneBookForUser returns company contacts plus personal contacts owned by ownerExt.
func (s *Store) ListPhoneBookForUser(ownerExt string) ([]PhoneBookEntry, error) {
	rows, err := s.db.Query(`
		SELECT id, owner_ext, first_name, last_name, company, title, department, phone_number, mobile_number, fax_number, extension, email, location_id
		FROM phonebook_entries WHERE owner_ext = '' OR owner_ext = ?
		ORDER BY first_name ASC, last_name ASC`, ownerExt)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PhoneBookEntry
	for rows.Next() {
		var c PhoneBookEntry
		if err := rows.Scan(&c.ID, &c.OwnerExt, &c.FirstName, &c.LastName, &c.Company, &c.Title, &c.Department, &c.PhoneNumber, &c.MobileNumber, &c.FaxNumber, &c.Extension, &c.Email, &c.LocationID); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CreatePhoneBookEntry inserts a Company or Personal Phone Book entry.
func (s *Store) CreatePhoneBookEntry(c PhoneBookEntry) (int64, error) {
	res, err := s.db.Exec(`
		INSERT INTO phonebook_entries (owner_ext, first_name, last_name, company, title, department, phone_number, mobile_number, fax_number, extension, email, location_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.OwnerExt, c.FirstName, c.LastName, c.Company, c.Title, c.Department, c.PhoneNumber, c.MobileNumber, c.FaxNumber, c.Extension, c.Email, c.LocationID)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// GetPhoneBookEntry fetches a phone book entry by ID.
func (s *Store) GetPhoneBookEntry(id int64) (*PhoneBookEntry, error) {
	var c PhoneBookEntry
	err := s.db.QueryRow(`
		SELECT id, owner_ext, first_name, last_name, company, title, department, phone_number, mobile_number, fax_number, extension, email, location_id
		FROM phonebook_entries WHERE id = ?`, id).
		Scan(&c.ID, &c.OwnerExt, &c.FirstName, &c.LastName, &c.Company, &c.Title, &c.Department, &c.PhoneNumber, &c.MobileNumber, &c.FaxNumber, &c.Extension, &c.Email, &c.LocationID)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// DeletePhoneBookEntry deletes a Company Phone Book entry by ID.
func (s *Store) DeletePhoneBookEntry(id int64) error {
	_, err := s.db.Exec(`DELETE FROM phonebook_entries WHERE id = ?`, id)
	return err
}
