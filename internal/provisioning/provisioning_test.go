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
	if len(exts) == 0 || len(tmpls) == 0 {
		t.Fatalf("expected seeded extension and phone template")
	}

	_, err = st.CreateProvisionedPhone(store.ProvisionedPhone{
		MAC:         "80:5E:C0:11:22:33",
		Vendor:      "yealink",
		Model:       "T54W",
		ExtensionID: exts[0].ID,
		TemplateID:  tmpls[0].ID,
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
}
