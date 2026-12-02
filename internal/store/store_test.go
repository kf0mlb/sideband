package store

import (
	"path/filepath"
	"testing"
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
}
