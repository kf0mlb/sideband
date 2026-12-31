package provisioning

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"strings"
	"text/template"

	"sideband/internal/store"
)

// PhoneRenderData is passed into PhoneTemplate.ConfigBody.
type PhoneRenderData struct {
	MAC           string
	Vendor        string
	Model         string
	Extension     string
	CallerID      string
	SIPSecret     string
	AuthID        string // SIP digest username; never falls back to Extension
	SIPServer     string
	SIPPort       int
	TransportCode int // Yealink: 0=UDP, 1=TCP, 2=TLS
	DirectoryURL  string
	WallpaperURL  string
	WallpaperFile string // base name of WallpaperURL (Yealink needs it for phone_setting.backgrounds)
	BLFKeys       []store.BLFKeyConfig
}

// RenderPhoneConfig renders a vendor provisioning file from a PhoneTemplate.
func RenderPhoneConfig(phone *store.ProvisionedPhone, ext *store.Extension, tmpl *store.PhoneTemplate, sipServer string, sipPort int, transport, directoryURL, wallpaperURL string) (string, error) {
	tCode := 0
	switch strings.ToLower(transport) {
	case "tcp":
		tCode = 1
	case "tls":
		tCode = 2
	}
	if sipPort <= 0 {
		sipPort = 5060
		if tCode == 2 {
			sipPort = 5061
		}
	}

	var blfKeys []store.BLFKeyConfig
	rawBLF := strings.TrimSpace(phone.BLFKeysJSON)
	if rawBLF == "" || rawBLF == "[]" {
		rawBLF = strings.TrimSpace(ext.BLFKeysJSON)
	}
	if rawBLF != "" {
		_ = json.Unmarshal([]byte(rawBLF), &blfKeys)
		for i := range blfKeys {
			if blfKeys[i].Type == "intercom" && blfKeys[i].Value != "" && !strings.HasPrefix(blfKeys[i].Value, "*90") {
				blfKeys[i].Value = "*90" + blfKeys[i].Value
			}
		}
	}

	if ext.SIPAuthID() == "" {
		return "", fmt.Errorf("extension %s has no SIP auth ID; refusing to render a phone config", ext.Number)
	}

	callerID := ext.CallerID
	if callerID == "" {
		callerID = ext.Number
	}

	data := PhoneRenderData{
		MAC:           phone.MAC,
		Vendor:        phone.Vendor,
		Model:         phone.Model,
		Extension:     ext.Number,
		CallerID:      callerID,
		SIPSecret:     ext.SIPSecret,
		AuthID:        ext.SIPAuthID(),
		SIPServer:     sipServer,
		SIPPort:       sipPort,
		TransportCode: tCode,
		DirectoryURL:  directoryURL,
		WallpaperURL:  wallpaperURL,
		WallpaperFile: wallpaperFileName(wallpaperURL),
		BLFKeys:       blfKeys,
	}

	parsed, err := template.New("prov").Parse(tmpl.ConfigBody)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := parsed.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

type yealinkDirectory struct {
	XMLName xml.Name         `xml:"YealinkIPPhoneDirectory"`
	Entries []directoryEntry `xml:"DirectoryEntry"`
}

type directoryEntry struct {
	Name      string `xml:"Name"`
	Telephone string `xml:"Telephone"`
}

// RenderYealinkDirectoryXML generates a Yealink Remote Phone Book XML document
// combining internal extensions and external Company Phone Book entries.
func RenderYealinkDirectoryXML(extensions []store.Extension, entries []store.PhoneBookEntry) ([]byte, error) {
	doc := yealinkDirectory{}
	for _, ext := range extensions {
		if !ext.Enabled {
			continue
		}
		name := ext.CallerID
		if name == "" {
			name = "Ext " + ext.Number
		}
		doc.Entries = append(doc.Entries, directoryEntry{
			Name:      name,
			Telephone: ext.Number,
		})
	}
	for _, e := range entries {
		full := strings.TrimSpace(e.FirstName + " " + e.LastName)
		if e.Company != "" {
			full += " (" + e.Company + ")"
		}
		tel := e.PhoneNumber
		if tel == "" {
			tel = e.Extension
		}
		if full != "" && tel != "" {
			doc.Entries = append(doc.Entries, directoryEntry{
				Name:      full,
				Telephone: tel,
			})
		}
	}
	out, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), out...), nil
}

// TrunkPreset defines pre-filled settings for common SIP providers and SBC gateways.
type TrunkPreset struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Host         string `json:"host"`
	Port         int    `json:"port"`
	Transport    string `json:"transport"`
	Codecs       string `json:"codecs"`
	IsSBCGateway bool   `json:"is_sbc_gateway"`
}

// BuiltinTrunkPresets returns built-in provider and gateway templates.
func BuiltinTrunkPresets() []TrunkPreset {
	return []TrunkPreset{
		{
			ID:        "twilio",
			Name:      "Twilio Elastic SIP Trunk",
			Host:      "your-trunk.pstn.twilio.com",
			Port:      5060,
			Transport: "udp",
			Codecs:    "PCMU,PCMA",
		},
		{
			ID:        "twilio-tls",
			Name:      "Twilio Elastic SIP (TLS)",
			Host:      "your-trunk.pstn.twilio.com",
			Port:      5061,
			Transport: "tls",
			Codecs:    "PCMU,PCMA",
		},
		{
			ID:           "yealink-sbc",
			Name:         "Yealink T54W / Branch SBC",
			Host:         "192.168.1.50",
			Port:         5060,
			Transport:    "tcp",
			Codecs:       "PCMU,PCMA,G722",
			IsSBCGateway: true,
		},
	}
}

// wallpaperFileName returns the last path segment of a wallpaper URL, without any query string.
func wallpaperFileName(u string) string {
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	if i := strings.LastIndex(u, "/"); i >= 0 {
		u = u[i+1:]
	}
	return u
}
