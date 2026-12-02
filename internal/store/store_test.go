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
