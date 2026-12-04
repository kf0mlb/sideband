package store

import (
	"path/filepath"
	"testing"
)

func TestDIDSyncAcrossAllEntities(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ext, err := st.GetExtensionByNumber("1001")
	if err != nil {
		t.Fatalf("GetExtensionByNumber(1001): %v", err)
	}
	didID, err := st.CreateDID(DID{Number: "+15736965150", Label: "Main"})
	if err != nil {
		t.Fatalf("CreateDID: %v", err)
	}

	// 1. Assign DID from Extension side -> verify DID target & inbound route & extension.assigned_did
	if err := st.SetExtensionDIDs(ext.ID, "+15736965150"); err != nil {
		t.Fatalf("SetExtensionDIDs: %v", err)
	}
	d, _ := st.GetDIDByNumber("+15736965150")
	if d.TargetType != "extension" || d.TargetID != "1001" {
		t.Fatalf("expected did target extension:1001, got %s:%s", d.TargetType, d.TargetID)
	}
	ext, _ = st.GetExtensionByNumber("1001")
	if ext.AssignedDID != "+15736965150" {
		t.Fatalf("expected ext.AssignedDID=+15736965150, got %q", ext.AssignedDID)
	}

	// 2. Reassign DID to Ring Group via SetTargetDIDs -> verify extension cleared & inbound route updated
	if err := st.SetTargetDIDs("ring_group", "2000", "+15736965150"); err != nil {
		t.Fatalf("SetTargetDIDs(ring_group): %v", err)
	}
	ext, _ = st.GetExtensionByNumber("1001")
	if ext.AssignedDID != "" {
		t.Fatalf("expected ext.AssignedDID cleared after reassigning to ring_group, got %q", ext.AssignedDID)
	}
	d, _ = st.GetDIDByNumber("+15736965150")
	if d.TargetType != "ring_group" || d.TargetID != "2000" {
		t.Fatalf("expected did target ring_group:2000, got %s:%s", d.TargetType, d.TargetID)
	}

	// 3. Remove DID from Ring Group -> verify target cleared
	if err := st.SetTargetDIDs("ring_group", "2000", ""); err != nil {
		t.Fatalf("SetTargetDIDs clear: %v", err)
	}
	d, _ = st.GetDIDByNumber("+15736965150")
	if d.TargetType != "" || d.TargetID != "" {
		t.Fatalf("expected cleared target, got %s:%s", d.TargetType, d.TargetID)
	}

	// 4. Assign DID to Location via UpdateDID -> verify Location.AssignedDIDs synced, then DeleteDID clears it
	locs, _ := st.ListLocations()
	locIDStr := "1"
	if len(locs) > 0 {
		locIDStr = strconvFormat(locs[0].ID)
	}
	if err := st.UpdateDID(DID{ID: didID, Number: "+15736965150", Label: "Main", TargetType: "location", TargetID: locIDStr}); err != nil {
		t.Fatalf("UpdateDID(location): %v", err)
	}
	locs, _ = st.ListLocations()
	if locs[0].AssignedDIDs != "+15736965150" {
		t.Fatalf("expected location AssignedDIDs=+15736965150, got %q", locs[0].AssignedDIDs)
	}
	if err := st.DeleteDID(didID); err != nil {
		t.Fatalf("DeleteDID: %v", err)
	}
	locs, _ = st.ListLocations()
	if locs[0].AssignedDIDs != "" {
		t.Fatalf("expected location AssignedDIDs cleared on DeleteDID, got %q", locs[0].AssignedDIDs)
	}
}

func strconvFormat(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
