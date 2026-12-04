package store

import (
	"strconv"
	"strings"
)

// ListDIDs returns all configured DIDs with their pinned trunk name and assigned extension numbers.
func (s *Store) ListDIDs() ([]DID, error) {
	rows, err := s.db.Query(`
		SELECT d.id, d.number, d.label, d.trunk_id, COALESCE(t.name, ''),
		       COALESCE((SELECT GROUP_CONCAT(e.number, ',')
		                 FROM extension_dids ed
		                 JOIN extensions e ON e.id = ed.extension_id
		                 WHERE ed.did_id = d.id), ''),
		       d.target_type, d.target_id
		FROM dids d
		LEFT JOIN trunks t ON t.id = d.trunk_id
		ORDER BY d.number ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DID
	for rows.Next() {
		var d DID
		if err := rows.Scan(&d.ID, &d.Number, &d.Label, &d.TrunkID, &d.TrunkName, &d.AssignedTo, &d.TargetType, &d.TargetID); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetDIDByNumber looks up a DID record by exact number or normalized digits.
func (s *Store) GetDIDByNumber(number string) (*DID, error) {
	number = strings.TrimSpace(number)
	if number == "" {
		return nil, nil
	}
	var d DID
	err := s.db.QueryRow(`
		SELECT d.id, d.number, d.label, d.trunk_id, COALESCE(t.name, ''), d.target_type, d.target_id
		FROM dids d
		LEFT JOIN trunks t ON t.id = d.trunk_id
		WHERE d.number = ?`, number).
		Scan(&d.ID, &d.Number, &d.Label, &d.TrunkID, &d.TrunkName, &d.TargetType, &d.TargetID)
	if err == nil {
		return &d, nil
	}
	// Fallback: match ignoring leading '+'
	stripped := strings.TrimPrefix(number, "+")
	err = s.db.QueryRow(`
		SELECT d.id, d.number, d.label, d.trunk_id, COALESCE(t.name, ''), d.target_type, d.target_id
		FROM dids d
		LEFT JOIN trunks t ON t.id = d.trunk_id
		WHERE LTRIM(d.number, '+') = ?`, stripped).
		Scan(&d.ID, &d.Number, &d.Label, &d.TrunkID, &d.TrunkName, &d.TargetType, &d.TargetID)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// CreateDID inserts a new DID and optionally assigns it to extensions or a call-handling target.
func (s *Store) CreateDID(d DID) (int64, error) {
	d.Number = strings.TrimSpace(d.Number)
	d.Label = strings.TrimSpace(d.Label)
	res, err := s.db.Exec(`INSERT INTO dids (number, label, trunk_id, target_type, target_id) VALUES (?, ?, ?, ?, ?)`,
		d.Number, d.Label, d.TrunkID, d.TargetType, strings.TrimSpace(d.TargetID))
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if id > 0 && d.AssignedTo != "" {
		_ = s.SetDIDExtensions(id, d.AssignedTo)
	}
	if d.TargetType != "" && strings.TrimSpace(d.TargetID) != "" {
		s.syncDIDInboundRoute(d.Number, d.Label, d.TrunkID, d.TargetType, strings.TrimSpace(d.TargetID))
	}
	return id, nil
}

// UpdateDID updates a DID's number, label, pinned trunk, target, and extension assignments.
func (s *Store) UpdateDID(d DID) error {
	d.Number = strings.TrimSpace(d.Number)
	d.Label = strings.TrimSpace(d.Label)
	if _, err := s.db.Exec(`UPDATE dids SET number = ?, label = ?, trunk_id = ?, target_type = ?, target_id = ? WHERE id = ?`,
		d.Number, d.Label, d.TrunkID, d.TargetType, strings.TrimSpace(d.TargetID), d.ID); err != nil {
		return err
	}
	if d.TargetType != "" && strings.TrimSpace(d.TargetID) != "" {
		s.syncDIDInboundRoute(d.Number, d.Label, d.TrunkID, d.TargetType, strings.TrimSpace(d.TargetID))
	} else {
		_, _ = s.db.Exec(`DELETE FROM inbound_routes WHERE did_pattern = ?`, d.Number)
	}
	s.syncLocationDIDMembership(d.Number, d.TargetType, strings.TrimSpace(d.TargetID))
	return s.SetDIDExtensions(d.ID, d.AssignedTo)
}

// DeleteDID deletes a DID by ID and cleans up extension, location, and inbound route references.
func (s *Store) DeleteDID(id int64) error {
	var didNum string
	_ = s.db.QueryRow(`SELECT number FROM dids WHERE id = ?`, id).Scan(&didNum)
	if _, err := s.db.Exec(`DELETE FROM dids WHERE id = ?`, id); err != nil {
		return err
	}
	if didNum != "" {
		_, _ = s.db.Exec(`UPDATE extensions SET assigned_did = '' WHERE assigned_did = ?`, didNum)
		_, _ = s.db.Exec(`DELETE FROM inbound_routes WHERE did_pattern = ?`, didNum)
		s.syncLocationDIDMembership(didNum, "", "")
	}
	return nil
}

// SetDIDExtensions replaces the extension assignments for didID using a comma-separated list of extension numbers.
func (s *Store) SetDIDExtensions(didID int64, extCSV string) error {
	if _, err := s.db.Exec(`DELETE FROM extension_dids WHERE did_id = ?`, didID); err != nil {
		return err
	}
	var didNum string
	_ = s.db.QueryRow(`SELECT number FROM dids WHERE id = ?`, didID).Scan(&didNum)
	if didNum != "" {
		_, _ = s.db.Exec(`UPDATE extensions SET assigned_did = '' WHERE assigned_did = ?`, didNum)
	}
	for _, part := range strings.Split(extCSV, ",") {
		num := strings.TrimSpace(part)
		if num == "" {
			continue
		}
		var extID int64
		if err := s.db.QueryRow(`SELECT id FROM extensions WHERE number = ?`, num).Scan(&extID); err == nil && extID > 0 {
			_, _ = s.db.Exec(`INSERT OR IGNORE INTO extension_dids (extension_id, did_id) VALUES (?, ?)`, extID, didID)
			if didNum != "" {
				_, _ = s.db.Exec(`UPDATE extensions SET assigned_did = ? WHERE id = ? AND assigned_did = ''`, didNum, extID)
			}
		}
	}
	return nil
}

// SetExtensionDIDs replaces the DID assignments for extID and syncs dids.target_type/target_id + inbound_routes.
func (s *Store) SetExtensionDIDs(extID int64, didCSV string) error {
	var extNum string
	_ = s.db.QueryRow(`SELECT number FROM extensions WHERE id = ?`, extID).Scan(&extNum)
	if _, err := s.db.Exec(`DELETE FROM extension_dids WHERE extension_id = ?`, extID); err != nil {
		return err
	}
	if extNum != "" {
		// Clear any DIDs previously targeting this extension.
		rows, _ := s.db.Query(`SELECT number FROM dids WHERE target_type = 'extension' AND target_id = ?`, extNum)
		var oldDIDs []string
		if rows != nil {
			for rows.Next() {
				var n string
				if rows.Scan(&n) == nil {
					oldDIDs = append(oldDIDs, n)
				}
			}
			rows.Close()
		}
		_, _ = s.db.Exec(`UPDATE dids SET target_type = '', target_id = '' WHERE target_type = 'extension' AND target_id = ?`, extNum)
		for _, oldNum := range oldDIDs {
			_, _ = s.db.Exec(`DELETE FROM inbound_routes WHERE did_pattern = ? AND destination_type = 'extension' AND destination_id = ?`, oldNum, extNum)
		}
	}
	var firstDID string
	for _, part := range strings.Split(didCSV, ",") {
		num := strings.TrimSpace(part)
		if num == "" {
			continue
		}
		if firstDID == "" {
			firstDID = num
		}
		if d, err := s.GetDIDByNumber(num); err == nil && d != nil && d.ID > 0 {
			_, _ = s.db.Exec(`INSERT OR IGNORE INTO extension_dids (extension_id, did_id) VALUES (?, ?)`, extID, d.ID)
			if extNum != "" {
				_, _ = s.db.Exec(`UPDATE dids SET target_type = 'extension', target_id = ? WHERE id = ?`, extNum, d.ID)
				s.syncDIDInboundRoute(d.Number, d.Label, d.TrunkID, "extension", extNum)
				s.syncLocationDIDMembership(d.Number, "extension", extNum)
			}
		}
	}
	_, _ = s.db.Exec(`UPDATE extensions SET assigned_did = ? WHERE id = ?`, firstDID, extID)
	return nil
}

// SetTargetDIDs assigns a list of DIDs to a call-handling target (ring_group, ivr, queue, conference, location)
// and ensures inbound routes (and location.assigned_dids) stay in sync.
func (s *Store) SetTargetDIDs(targetType, targetID, didCSV string) error {
	targetType = strings.TrimSpace(targetType)
	targetID = strings.TrimSpace(targetID)
	if targetType == "" || targetID == "" {
		return nil
	}
	// Remove inbound routes for DIDs previously assigned to this target.
	rows, _ := s.db.Query(`SELECT number FROM dids WHERE target_type = ? AND target_id = ?`, targetType, targetID)
	var oldDIDs []string
	if rows != nil {
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil {
				oldDIDs = append(oldDIDs, n)
			}
		}
		rows.Close()
	}
	if _, err := s.db.Exec(`UPDATE dids SET target_type = '', target_id = '' WHERE target_type = ? AND target_id = ?`, targetType, targetID); err != nil {
		return err
	}
	for _, oldNum := range oldDIDs {
		_, _ = s.db.Exec(`DELETE FROM inbound_routes WHERE did_pattern = ? AND destination_type = ? AND destination_id = ?`, oldNum, targetType, targetID)
	}
	for _, part := range strings.Split(didCSV, ",") {
		num := strings.TrimSpace(part)
		if num == "" {
			continue
		}
		if d, err := s.GetDIDByNumber(num); err == nil && d != nil && d.ID > 0 {
			_, _ = s.db.Exec(`UPDATE dids SET target_type = ?, target_id = ? WHERE id = ?`, targetType, targetID, d.ID)
			_, _ = s.db.Exec(`DELETE FROM extension_dids WHERE did_id = ?`, d.ID)
			_, _ = s.db.Exec(`UPDATE extensions SET assigned_did = '' WHERE assigned_did = ?`, d.Number)
			if targetType != "location" {
				s.syncDIDInboundRoute(d.Number, d.Label, d.TrunkID, targetType, targetID)
			} else {
				_, _ = s.db.Exec(`DELETE FROM inbound_routes WHERE did_pattern = ?`, d.Number)
			}
		}
	}
	return nil
}

// syncLocationDIDMembership keeps locations.assigned_dids in sync when a DID's target is set or cleared.
func (s *Store) syncLocationDIDMembership(didNum, targetType, targetID string) {
	didNum = strings.TrimSpace(didNum)
	if didNum == "" {
		return
	}
	locs, err := s.ListLocations()
	if err != nil {
		return
	}
	for _, loc := range locs {
		parts := strings.Split(loc.AssignedDIDs, ",")
		var kept []string
		has := false
		for _, p := range parts {
			t := strings.TrimSpace(p)
			if t == "" {
				continue
			}
			if t == didNum {
				has = true
				if targetType == "location" && targetID == strconv.FormatInt(loc.ID, 10) {
					kept = append(kept, t)
				}
			} else {
				kept = append(kept, t)
			}
		}
		if !has && targetType == "location" && targetID == strconv.FormatInt(loc.ID, 10) {
			kept = append(kept, didNum)
		}
		updated := strings.Join(kept, ",")
		if updated != loc.AssignedDIDs {
			_, _ = s.db.Exec(`UPDATE locations SET assigned_dids = ? WHERE id = ?`, updated, loc.ID)
		}
	}
}

func (s *Store) syncDIDInboundRoute(didNum, label string, trunkID *int64, targetType, targetID string) {
	if didNum == "" || targetType == "" || targetID == "" {
		return
	}
	var existingID int64
	if err := s.db.QueryRow(`SELECT id FROM inbound_routes WHERE did_pattern = ?`, didNum).Scan(&existingID); err == nil && existingID > 0 {
		_, _ = s.db.Exec(`UPDATE inbound_routes SET destination_type = ?, destination_id = ?, trunk_id = COALESCE(?, trunk_id) WHERE id = ?`,
			targetType, targetID, trunkID, existingID)
		return
	}
	name := label
	if name == "" {
		name = "DID -> " + targetType + " " + targetID
	}
	_, _ = s.CreateInboundRoute(InboundRoute{
		Name:            name,
		DIDPattern:      didNum,
		TrunkID:         trunkID,
		DestinationType: targetType,
		DestinationID:   targetID,
		Priority:        50,
		Enabled:         true,
	})
}

// SyncDIDFromInboundRoute ensures a concrete inbound DID route is also registered in dids,
// linked to its target extension in extension_dids, and populates extensions.assigned_did if blank.
func (s *Store) SyncDIDFromInboundRoute(didPattern, label, destType, destID string, trunkID *int64) {
	didNum := strings.TrimSpace(didPattern)
	if didNum == "" || strings.Contains(didNum, "*") {
		return
	}
	_, _ = s.db.Exec(`INSERT OR IGNORE INTO dids (number, label, trunk_id) VALUES (?, ?, ?)`, didNum, strings.TrimSpace(label), trunkID)
	if trunkID != nil && *trunkID > 0 {
		_, _ = s.db.Exec(`UPDATE dids SET trunk_id = ? WHERE number = ? AND trunk_id IS NULL`, *trunkID, didNum)
	}
	var didID int64
	if err := s.db.QueryRow(`SELECT id FROM dids WHERE number = ?`, didNum).Scan(&didID); err != nil || didID <= 0 {
		return
	}
	if destType == "extension" && strings.TrimSpace(destID) != "" {
		var extID int64
		if err := s.db.QueryRow(`SELECT id FROM extensions WHERE number = ?`, strings.TrimSpace(destID)).Scan(&extID); err == nil && extID > 0 {
			_, _ = s.db.Exec(`INSERT OR IGNORE INTO extension_dids (extension_id, did_id) VALUES (?, ?)`, extID, didID)
			_, _ = s.db.Exec(`UPDATE extensions SET assigned_did = ? WHERE id = ? AND assigned_did = ''`, didNum, extID)
		}
	}
}

// ListDIDsForExtension returns all DIDs available for an extension to use as outbound caller ID:
// 1) DIDs directly targeting this extension (or in extension_dids),
// 2) DIDs assigned to any Ring Group or Call Queue this extension is a member/agent of,
// 3) The extension's OutboundCID / AssignedDID.
func (s *Store) ListDIDsForExtension(extNumber string) ([]DID, error) {
	rows, err := s.db.Query(`
		SELECT d.id, d.number, d.label, d.trunk_id, COALESCE(t.name, ''), d.target_type, d.target_id
		FROM dids d
		JOIN extension_dids ed ON ed.did_id = d.id
		JOIN extensions e ON e.id = ed.extension_id
		LEFT JOIN trunks t ON t.id = d.trunk_id
		WHERE e.number = ?
		ORDER BY d.number ASC`, extNumber)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DID
	seen := make(map[string]bool)
	for rows.Next() {
		var d DID
		if err := rows.Scan(&d.ID, &d.Number, &d.Label, &d.TrunkID, &d.TrunkName, &d.TargetType, &d.TargetID); err != nil {
			return nil, err
		}
		seen[d.Number] = true
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Build set of Ring Groups and Call Queues this extension belongs to.
	rgMember := make(map[string]string)
	if rgs, err := s.ListRingGroups(); err == nil {
		for _, rg := range rgs {
			if csvHasExt(rg.Members, extNumber) {
				rgMember[rg.Number] = rg.Name
			}
		}
	}
	qAgent := make(map[string]string)
	if qs, err := s.ListCallQueues(); err == nil {
		for _, q := range qs {
			if csvHasExt(q.Agents, extNumber) {
				qAgent[q.Number] = q.Name
			}
		}
	}

	if allDIDs, err := s.ListDIDs(); err == nil {
		for _, d := range allDIDs {
			if seen[d.Number] {
				continue
			}
			if d.TargetType == "extension" && d.TargetID == extNumber {
				seen[d.Number] = true
				out = append(out, d)
			} else if d.TargetType == "ring_group" {
				if name, ok := rgMember[d.TargetID]; ok {
					if d.Label == "" {
						d.Label = "RG: " + name
					}
					seen[d.Number] = true
					out = append(out, d)
				}
			} else if d.TargetType == "queue" {
				if name, ok := qAgent[d.TargetID]; ok {
					if d.Label == "" {
						d.Label = "Queue: " + name
					}
					seen[d.Number] = true
					out = append(out, d)
				}
			}
		}
	}

	// Include profile OutboundCID and AssignedDID if not already in the list.
	if ext, eErr := s.GetExtensionByNumber(extNumber); eErr == nil {
		for _, candidate := range []string{ext.OutboundCID, ext.AssignedDID} {
			candidate = strings.TrimSpace(candidate)
			if candidate == "" || seen[candidate] {
				continue
			}
			seen[candidate] = true
			if existing, gErr := s.GetDIDByNumber(candidate); gErr == nil && existing != nil {
				out = append(out, *existing)
			} else {
				out = append(out, DID{Number: candidate, Label: "Profile"})
			}
		}
	}
	return out, nil
}

func csvHasExt(csv, target string) bool {
	for _, part := range strings.Split(csv, ",") {
		if strings.TrimSpace(part) == target {
			return true
		}
	}
	return false
}
