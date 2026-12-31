package provisioning

import (
	"encoding/xml"
	"path/filepath"
	"strings"
	"testing"

	"sideband/internal/store"
)

func TestYealinkProvisioningAndDirectoryXML(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "prov.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	exts, _ := st.ListExtensions()
	tmpls, _ := st.ListPhoneTemplates()
	if len(exts) == 0 || len(tmpls) < 6 {
		t.Fatalf("expected seeded extension and 6 vendor phone templates, got exts=%d tmpls=%d", len(exts), len(tmpls))
	}

	var yealinkTmpl store.PhoneTemplate
	for _, tm := range tmpls {
		if tm.Vendor == "yealink" {
			yealinkTmpl = tm
			break
		}
	}
	if yealinkTmpl.ID == 0 {
		t.Fatalf("expected seeded yealink template")
	}

	_, err = st.CreateProvisionedPhone(store.ProvisionedPhone{
		MAC:         "80:5E:C0:11:22:33",
		Vendor:      "yealink",
		Model:       "T54W",
		ExtensionID: exts[0].ID,
		TemplateID:  yealinkTmpl.ID,
		BLFKeysJSON: `[{"key":1,"type":"blf","value":"701","label":"Park 1"}]`,
	})
	if err != nil {
		t.Fatalf("CreateProvisionedPhone: %v", err)
	}

	phone, ext, tmpl, err := st.GetProvisionedPhoneByMAC("805ec0112233")
	if err != nil {
		t.Fatalf("GetProvisionedPhoneByMAC: %v", err)
	}

	cfg, err := RenderPhoneConfig(phone, ext, tmpl, "pbx.example.com", 5061, "tls", "https://pbx.example.com/directory/yealink.xml", "https://pbx.example.com/prov/wallpaper.jpg")
	if err != nil {
		t.Fatalf("RenderPhoneConfig: %v", err)
	}
	if !strings.Contains(cfg, "account.1.user_name = 1001") || !strings.Contains(cfg, "linekey.1.value = 701") || !strings.Contains(cfg, "wallpaper_upload.url = https://pbx.example.com/prov/wallpaper.jpg") {
		t.Fatalf("unexpected rendered config:\n%s", cfg)
	}

	xmlBytes, err := RenderYealinkDirectoryXML(exts, []store.PhoneBookEntry{
		{FirstName: "Twilio", LastName: "Support", Company: "Twilio", PhoneNumber: "+18005551234"},
	})
	if err != nil {
		t.Fatalf("RenderYealinkDirectoryXML: %v", err)
	}
	if !strings.Contains(string(xmlBytes), "<YealinkIPPhoneDirectory>") || !strings.Contains(string(xmlBytes), "+18005551234") {
		t.Fatalf("unexpected directory XML:\n%s", string(xmlBytes))
	}

	// Verify all seeded vendor templates render valid configs (including BLF keys) without template errors.
	var foundX3U, foundT46S bool
	for _, tm := range tmpls {
		if tm.Vendor == "fanvil" && tm.Model == "X3U" {
			foundX3U = true
		}
		if tm.Vendor == "yealink" && tm.Model == "T46S" {
			foundT46S = true
		}
		p := &store.ProvisionedPhone{
			MAC:         "001122334455",
			Vendor:      tm.Vendor,
			Model:       tm.Model,
			BLFKeysJSON: `[{"key":2,"type":"line","label":"Line 2"},{"key":3,"type":"blf","value":"1002","label":"Reception"},{"key":4,"type":"intercom","value":"1003","label":"Front Desk"}]`,
		}
		out, rErr := RenderPhoneConfig(p, &exts[0], &tm, "pbx.example.com", 5060, "udp", "https://pbx.example.com/directory/yealink.xml", "https://pbx.example.com/prov/wallpaper.jpg")
		if rErr != nil || !strings.Contains(out, exts[0].Number) || !strings.Contains(out, "https://pbx.example.com/prov/wallpaper.jpg") {
			t.Fatalf("failed rendering template %s (%s) with wallpaper: err=%v out:\n%s", tm.Name, tm.Vendor, rErr, out)
		}
		if tm.Vendor == "fanvil" && (!strings.Contains(out, "<Enable_Reg>1</Enable_Reg>") || !strings.Contains(out, "<Sidekey_Config1>") || !strings.Contains(out, "<Type>2</Type>") || !strings.Contains(out, "*901003@1/f*901003") || !strings.Contains(out, "<Auto_Etc_Url>https://pbx.example.com/prov/wallpaper.jpg</Auto_Etc_Url>")) {
			t.Fatalf("expected Fanvil template to include Enable_Reg, Sidekey_Config1 line key, intercom *901003, and Auto_Etc_Url, got:\n%s", out)
		}
		if tm.Vendor == "yealink" && (!strings.Contains(out, "linekey.2.type = 15") || !strings.Contains(out, "linekey.4.value = *901003") || !strings.Contains(out, "wallpaper_upload.url = https://pbx.example.com/prov/wallpaper.jpg")) {
			t.Fatalf("expected Yealink template to include Line (15), intercom *901003, and wallpaper_upload.url, got:\n%s", out)
		}
	}
	if !foundX3U || !foundT46S {
		t.Fatalf("expected Fanvil X3U (found=%v) and Yealink T46S (found=%v) templates to be seeded", foundX3U, foundT46S)
	}

	// Verify RenderPhoneConfig falls back to ext.BLFKeysJSON when phone.BLFKeysJSON is empty.
	extWithBLF := exts[0]
	extWithBLF.BLFKeysJSON = `[{"key":2,"type":"blf","value":"1002","label":"Sales"}]`
	outFallback, err := RenderPhoneConfig(&store.ProvisionedPhone{MAC: "001122334455", Vendor: "yealink", Model: "T54W", BLFKeysJSON: "[]"}, &extWithBLF, &yealinkTmpl, "pbx.example.com", 5060, "udp", "", "")
	if err != nil || !strings.Contains(outFallback, "linekey.2.value = 1002") {
		t.Fatalf("expected fallback to extension BLFKeysJSON, got err=%v out:\n%s", err, outFallback)
	}
}

func TestProvisioningUsesSeparateAuthID(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "authid.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	ext, _ := st.GetExtensionByNumber("1001")
	ext.AuthID = "alice-auth"
	if err := st.UpdateExtension(*ext); err != nil {
		t.Fatalf("UpdateExtension: %v", err)
	}
	tmpls, _ := st.ListPhoneTemplates()
	want := map[string]string{
		"yealink":     "account.1.auth_name = alice-auth",
		"poly":        `reg.1.auth.userId="alice-auth"`,
		"grandstream": "<P36>alice-auth</P36>",
		"snom":        `>alice-auth</user_pname>`,
		"fanvil":      "<Register_User>alice-auth</Register_User>",
	}
	seen := map[string]bool{}
	for _, tm := range tmpls {
		if tm.Vendor == "cisco" {
			t.Fatalf("cisco template should no longer be seeded")
		}
		needle, ok := want[tm.Vendor]
		if !ok || seen[tm.Vendor] {
			continue
		}
		seen[tm.Vendor] = true
		tm := tm
		id, err := st.CreateProvisionedPhone(store.ProvisionedPhone{MAC: "00:11:22:33:44:" + tm.Vendor[:2], Vendor: tm.Vendor, Model: tm.Model, ExtensionID: ext.ID, TemplateID: tm.ID})
		_ = id
		if err != nil {
			t.Fatalf("%s CreateProvisionedPhone: %v", tm.Vendor, err)
		}
		fresh, _ := st.GetExtensionByNumber("1001")
		phone := &store.ProvisionedPhone{MAC: "001122334455", Vendor: tm.Vendor, Model: tm.Model}
		cfg, err := RenderPhoneConfig(phone, fresh, &tm, "pbx.example.com", 5060, "udp", "", "")
		if err != nil {
			t.Fatalf("%s render: %v", tm.Vendor, err)
		}
		if !strings.Contains(cfg, needle) {
			t.Fatalf("%s: expected %q in:\n%s", tm.Vendor, needle, cfg)
		}
	}
	if len(seen) != len(want) {
		t.Fatalf("missing vendors, saw %v", seen)
	}
}

func TestFanvilVOIPConfigFile(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "fanvil.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	ext, _ := st.GetExtensionByNumber("1001")
	ext.BLFKeysJSON = `[{"key":1,"type":"line","label":"Main"},{"key":2,"type":"blf","value":"1002","label":"Bob"},{"key":3,"type":"park","value":"701","label":"Park"},{"key":4,"type":"intercom","value":"1002","label":"IC"}]`
	tmpls, _ := st.ListPhoneTemplates()
	var tm store.PhoneTemplate
	for _, c := range tmpls {
		if c.Vendor == "fanvil" {
			tm = c
			break
		}
	}
	phone := &store.ProvisionedPhone{MAC: "0c383e000001", Vendor: "fanvil", Model: "X3U"}
	cfg, err := RenderPhoneConfig(phone, ext, &tm, "pbx.example.com", 5060, "udp", "", "https://pbx.example.com/prov/wallpaper.jpg")
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	for _, want := range []string{
		"<VOIP_CONFIG_FILE>", "<Register_Addr>pbx.example.com</Register_Addr>", "<Phone_Number>1001</Phone_Number>",
		"<ID>Fkey1</ID>\n<Type>2</Type>\n<Value>SIP1</Value>",
		"<Value>1002@1/bb*201002</Value>", "<Value>701@1/c701</Value>", "<Value>*901002@1/f*901002</Value>",
		"<Auto_Etc_Url>https://pbx.example.com/prov/wallpaper.jpg</Auto_Etc_Url>",
	} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("missing %q in:\n%s", want, cfg)
		}
	}
	// Must be well-formed XML.
	d := xml.NewDecoder(strings.NewReader(cfg))
	for {
		if _, err := d.Token(); err != nil {
			if err.Error() == "EOF" {
				break
			}
			t.Fatalf("rendered Fanvil config is not well-formed XML: %v\n%s", err, cfg)
		}
	}
}

func TestProvisioningRefusesBlankAuthID(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "blank.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	ext, _ := st.GetExtensionByNumber("1001")
	ext.AuthID = ""
	tmpls, _ := st.ListPhoneTemplates()
	phone := &store.ProvisionedPhone{MAC: "001122334455", Vendor: tmpls[0].Vendor, Model: tmpls[0].Model}
	if out, err := RenderPhoneConfig(phone, ext, &tmpls[0], "pbx.example.com", 5060, "udp", "", ""); err == nil {
		t.Fatalf("expected render to refuse a blank auth ID, got:\n%s", out)
	}
}
