package store

import (
	"path/filepath"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestStoreSeedAndStandaloneVoicemail(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	exts, err := st.ListExtensions()
	if err != nil {
		t.Fatalf("ListExtensions: %v", err)
	}
	if len(exts) != 2 {
		t.Fatalf("expected 2 seeded extensions, got %d", len(exts))
	}

	vmID, err := st.CreateVoicemailBox(VoicemailBox{Name: "Store 042 Ring Group VM", PIN: "9999"})
	if err != nil {
		t.Fatalf("CreateVoicemailBox: %v", err)
	}
	if vmID <= 0 {
		t.Fatalf("expected positive voicemail box id, got %d", vmID)
	}

	vms, err := st.ListVoicemailBoxes()
	if err != nil {
		t.Fatalf("ListVoicemailBoxes: %v", err)
	}
	if len(vms) != 2 {
		t.Fatalf("expected 2 voicemail boxes, got %d", len(vms))
	}

	if _, err := st.CreateExtension(Extension{Number: "101", SIPSecret: "s"}); err == nil {
		t.Fatalf("expected 3-digit extension to be rejected")
	}

	confID, err := st.CreateConferenceRoom("8000", "Executive Bridge")
	if err != nil {
		t.Fatalf("CreateConferenceRoom: %v", err)
	}
	rooms, err := st.ListConferenceRooms()
	if err != nil || len(rooms) != 1 || len(rooms[0].CurrentPIN) != 6 {
		t.Fatalf("unexpected conference rooms: %+v err=%v", rooms, err)
	}
	_ = confID
}

func TestBackupToWALConsistent(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "live.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if _, err := st.CreateExtension(Extension{Number: "1099", SIPSecret: "waltest", Enabled: true}); err != nil {
		t.Fatalf("CreateExtension: %v", err)
	}
	backupPath, err := st.BackupTo(filepath.Join(dir, "backups"))
	if err != nil {
		t.Fatalf("BackupTo: %v", err)
	}

	restored, err := Open(backupPath)
	if err != nil {
		t.Fatalf("Open backup: %v", err)
	}
	defer restored.Close()

	ext, err := restored.GetExtensionByNumber("1099")
	if err != nil || ext.Number != "1099" {
		t.Fatalf("expected extension 1099 in WAL backup, got ext=%+v err=%v", ext, err)
	}
}

func TestLocationReceptionistDerivedAccess(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "rec.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// Create 2 receptionists + shared ring group + 3 branches
	if _, err := st.CreateExtension(Extension{Number: "2001", SIPSecret: "s1", Enabled: true}); err != nil {
		t.Fatalf("CreateExtension 2001: %v", err)
	}
	if _, err := st.CreateExtension(Extension{Number: "2002", SIPSecret: "s2", Enabled: true}); err != nil {
		t.Fatalf("CreateExtension 2002: %v", err)
	}
	if _, err := st.CreateRingGroup(RingGroup{Number: "6000", Name: "Shared Reception", Members: "2001,2002"}); err != nil {
		t.Fatalf("CreateRingGroup: %v", err)
	}
	locA, err := st.CreateLocation(Location{Name: "Branch A", SiteCode: "02", ReceptionistType: "extension", ReceptionistID: "2001"})
	if err != nil {
		t.Fatalf("CreateLocation A: %v", err)
	}
	locShared, err := st.CreateLocation(Location{Name: "Branch Shared", SiteCode: "03", ReceptionistType: "ring_group", ReceptionistID: "6000"})
	if err != nil {
		t.Fatalf("CreateLocation Shared: %v", err)
	}
	locB, err := st.CreateLocation(Location{Name: "Branch B", SiteCode: "04", ReceptionistType: "extension", ReceptionistID: "2002"})
	if err != nil {
		t.Fatalf("CreateLocation B: %v", err)
	}

	got2001, err := st.ListAccessibleLocationIDs("2001")
	if err != nil {
		t.Fatalf("ListAccessibleLocationIDs 2001: %v", err)
	}
	has := func(list []int64, id int64) bool {
		for _, v := range list {
			if v == id {
				return true
			}
		}
		return false
	}
	if !has(got2001, locA) || !has(got2001, locShared) || has(got2001, locB) {
		t.Fatalf("unexpected accessible locations for 2001: %v (want %d and %d, not %d)", got2001, locA, locShared, locB)
	}
}

func TestExtensionSIPAuthID(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ext, err := st.GetExtensionByNumber("1001")
	if err != nil {
		t.Fatalf("GetExtensionByNumber: %v", err)
	}
	if len(ext.SIPAuthID()) != 10 || ext.SIPAuthID() == "1001" {
		t.Fatalf("expected seeded extension to be backfilled with a generated auth ID, got %q", ext.SIPAuthID())
	}

	ext.AuthID = "alice.admin-01"
	if err := st.UpdateExtension(*ext); err != nil {
		t.Fatalf("UpdateExtension: %v", err)
	}
	got, _ := st.GetExtensionByNumber("1001")
	if got.AuthID != "alice.admin-01" || got.SIPAuthID() != "alice.admin-01" {
		t.Fatalf("expected stored auth ID, got %q", got.AuthID)
	}

	other, _ := st.GetExtensionByNumber("1002")
	for _, bad := range []string{"alice.admin-01", "1001", "ab", "bad id!"} {
		other.AuthID = bad
		if err := st.UpdateExtension(*other); err == nil {
			t.Fatalf("expected auth ID %q to be rejected", bad)
		}
	}
	// A new extension number may not collide with an existing auth ID.
	if _, err := st.CreateExtension(Extension{Number: "1099", SIPSecret: "s", AuthID: "alice.admin-01", Enabled: true}); err == nil {
		t.Fatalf("expected duplicate auth ID on create to be rejected")
	}
	// Blank on update keeps the current value; blank on create generates one. Never the number.
	got.AuthID = ""
	if err := st.UpdateExtension(*got); err != nil {
		t.Fatalf("blank AuthID update: %v", err)
	}
	got, _ = st.GetExtensionByNumber("1001")
	if got.AuthID != "alice.admin-01" {
		t.Fatalf("expected blank update to keep existing auth ID, got %q", got.AuthID)
	}
	if _, err := st.CreateExtension(Extension{Number: "1098", SIPSecret: "s", Enabled: true}); err != nil {
		t.Fatalf("create: %v", err)
	}
	new98, _ := st.GetExtensionByNumber("1098")
	if len(new98.AuthID) != 10 || new98.AuthID == "1098" {
		t.Fatalf("expected generated auth ID on create, got %q", new98.AuthID)
	}
}

func TestLegacyWebPasswordSeparatedFromSIPSecret(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	// Simulate a legacy account: no web hash, user's password stored as the SIP secret.
	if _, err := st.db.Exec(`UPDATE extensions SET web_password_hash = '', sip_secret = 'doughboy', auth_id = '' WHERE number = '1001'`); err != nil {
		t.Fatal(err)
	}
	st.Close()

	st, err = Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer st.Close()
	ext, _ := st.GetExtensionByNumber("1001")
	if ext.SIPSecret == "doughboy" || len(ext.SIPSecret) != 24 {
		t.Fatalf("expected SIP secret to be replaced, got %q", ext.SIPSecret)
	}
	if ext.WebPasswordHash == "" || len(ext.AuthID) != 10 {
		t.Fatalf("expected web hash and generated auth ID, got hash=%q auth=%q", ext.WebPasswordHash, ext.AuthID)
	}
	if bcrypt.CompareHashAndPassword([]byte(ext.WebPasswordHash), []byte("doughboy")) != nil {
		t.Fatalf("expected the old password to remain the web login password")
	}
}
