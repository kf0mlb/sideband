package provisioning

import (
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

	cfg, err := RenderPhoneConfig(phone, ext, tmpl, "pbx.example.com", 5061, "tls", "https://pbx.example.com/directory/yealink.xml")
	if err != nil {
		t.Fatalf("RenderPhoneConfig: %v", err)
	}
	if !strings.Contains(cfg, "account.1.user_name = 1001") || !strings.Contains(cfg, "linekey.1.value = 701") {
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
		out, rErr := RenderPhoneConfig(p, &exts[0], &tm, "pbx.example.com", 5060, "udp", "https://pbx.example.com/directory/yealink.xml")
		if rErr != nil || !strings.Contains(out, exts[0].Number) {
			t.Fatalf("failed rendering template %s (%s): err=%v", tm.Name, tm.Vendor, rErr)
		}
		if tm.Vendor == "fanvil" && (!strings.Contains(out, "<EnableReg>1</EnableReg>") || !strings.Contains(out, "<dsskey>") || !strings.Contains(out, "<Type>2</Type>") || !strings.Contains(out, "*901003")) {
			t.Fatalf("expected Fanvil template to include EnableReg, dsskey Line, and intercom *901003, got:\n%s", out)
		}
		if tm.Vendor == "yealink" && (!strings.Contains(out, "linekey.2.type = 15") || !strings.Contains(out, "linekey.4.value = *901003")) {
			t.Fatalf("expected Yealink template to include Line (15) and intercom *901003, got:\n%s", out)
		}
	}
	if !foundX3U || !foundT46S {
		t.Fatalf("expected Fanvil X3U (found=%v) and Yealink T46S (found=%v) templates to be seeded", foundX3U, foundT46S)
	}
}
