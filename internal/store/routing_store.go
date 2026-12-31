package store

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"strings"
	"time"
)

// IsValid4DigitExtension enforces the 4-digit extension standard (0000-9999).
func IsValid4DigitExtension(num string) bool {
	if len(num) != 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		if num[i] < '0' || num[i] > '9' {
			return false
		}
	}
	return true
}

// ListDepartments returns all departments.
func (s *Store) ListDepartments() ([]Department, error) {
	rows, err := s.db.Query(`SELECT id, name, location_id, hours_json, holidays_json FROM departments ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Department
	for rows.Next() {
		var d Department
		if err := rows.Scan(&d.ID, &d.Name, &d.LocationID, &d.HoursJSON, &d.HolidaysJSON); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// CreateDepartment inserts a department with office hours and holidays JSON.
func (s *Store) CreateDepartment(d Department) (int64, error) {
	if d.HoursJSON == "" {
		d.HoursJSON = "[]"
	}
	if d.HolidaysJSON == "" {
		d.HolidaysJSON = "[]"
	}
	res, err := s.db.Exec(`INSERT INTO departments (name, location_id, hours_json, holidays_json) VALUES (?, ?, ?, ?)`,
		d.Name, d.LocationID, d.HoursJSON, d.HolidaysJSON)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListAudioPrompts returns all audio prompts and MOH tracks.
func (s *Store) ListAudioPrompts() ([]AudioPrompt, error) {
	rows, err := s.db.Query(`SELECT id, name, file_path, kind FROM audio_prompts ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AudioPrompt
	for rows.Next() {
		var p AudioPrompt
		if err := rows.Scan(&p.ID, &p.Name, &p.FilePath, &p.Kind); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetAudioPrompt fetches an audio prompt by ID.
func (s *Store) GetAudioPrompt(id int64) (*AudioPrompt, error) {
	var p AudioPrompt
	err := s.db.QueryRow(`SELECT id, name, file_path, kind FROM audio_prompts WHERE id = ?`, id).
		Scan(&p.ID, &p.Name, &p.FilePath, &p.Kind)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// CreateAudioPrompt registers an audio prompt or MOH track.
func (s *Store) CreateAudioPrompt(p AudioPrompt) (int64, error) {
	if p.Kind == "" {
		p.Kind = "prompt"
	}
	res, err := s.db.Exec(`INSERT INTO audio_prompts (name, file_path, kind) VALUES (?, ?, ?)`, p.Name, p.FilePath, p.Kind)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListRingGroups returns all configured ring groups.
func (s *Store) ListRingGroups() ([]RingGroup, error) {
	rows, err := s.db.Query(`SELECT id, number, name, strategy, members, ring_timeout_sec, overflow_type, overflow_id, prompt_id, tts_text FROM ring_groups ORDER BY number ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RingGroup
	for rows.Next() {
		var rg RingGroup
		if err := rows.Scan(&rg.ID, &rg.Number, &rg.Name, &rg.Strategy, &rg.Members, &rg.RingTimeoutSec, &rg.OverflowType, &rg.OverflowID, &rg.PromptID, &rg.TTSText); err != nil {
			return nil, err
		}
		out = append(out, rg)
	}
	return out, rows.Err()
}

// GetRingGroupByNumber fetches a ring group by its dialable number.
func (s *Store) GetRingGroupByNumber(number string) (*RingGroup, error) {
	var rg RingGroup
	err := s.db.QueryRow(`SELECT id, number, name, strategy, members, ring_timeout_sec, overflow_type, overflow_id, prompt_id, tts_text FROM ring_groups WHERE number = ?`, number).
		Scan(&rg.ID, &rg.Number, &rg.Name, &rg.Strategy, &rg.Members, &rg.RingTimeoutSec, &rg.OverflowType, &rg.OverflowID, &rg.PromptID, &rg.TTSText)
	if err != nil {
		return nil, err
	}
	return &rg, nil
}

// UpdateRingGroup updates an existing ring group.
func (s *Store) UpdateRingGroup(rg RingGroup) error {
	_, err := s.db.Exec(`UPDATE ring_groups SET number = ?, name = ?, strategy = ?, members = ?, ring_timeout_sec = ?, overflow_type = ?, overflow_id = ?, prompt_id = ?, tts_text = ? WHERE id = ?`,
		rg.Number, rg.Name, rg.Strategy, rg.Members, rg.RingTimeoutSec, rg.OverflowType, rg.OverflowID, rg.PromptID, rg.TTSText, rg.ID)
	return err
}

// UpdateIVR updates an existing IVR menu.
func (s *Store) UpdateIVR(ivr IVR) error {
	_, err := s.db.Exec(`UPDATE ivrs SET number = ?, name = ?, prompt_id = ?, tts_text = ?, timeout_sec = ?, options_json = ?, timeout_dest_type = ?, timeout_dest_id = ? WHERE id = ?`,
		ivr.Number, ivr.Name, ivr.PromptID, ivr.TTSText, ivr.TimeoutSec, ivr.OptionsJSON, ivr.TimeoutDestType, ivr.TimeoutDestID, ivr.ID)
	return err
}

// UpdateCallQueue updates an existing call queue.
func (s *Store) UpdateCallQueue(q CallQueue) error {
	rec := 0
	if q.RecordCalls {
		rec = 1
	}
	_, err := s.db.Exec(`UPDATE call_queues SET number = ?, name = ?, strategy = ?, moh_prompt_id = ?, tts_text = ?, agents = ?, max_wait_sec = ?, overflow_type = ?, overflow_id = ?, record_calls = ? WHERE id = ?`,
		q.Number, q.Name, q.Strategy, q.MOHPromptID, q.TTSText, q.Agents, q.MaxWaitSec, q.OverflowType, q.OverflowID, rec, q.ID)
	return err
}

// UpdateConferenceRoom updates a conference room's number and name.
func (s *Store) UpdateConferenceRoom(id int64, number, name string) error {
	if !IsValid4DigitExtension(number) {
		return fmt.Errorf("conference room number %q must be 4 digits", number)
	}
	_, err := s.db.Exec(`UPDATE conference_rooms SET number = ?, name = ? WHERE id = ?`, number, name, id)
	return err
}

// DeleteRingGroup deletes a ring group by ID.
func (s *Store) DeleteRingGroup(id int64) error {
	_, err := s.db.Exec(`DELETE FROM ring_groups WHERE id = ?`, id)
	return err
}

// DeleteCallQueue deletes a call queue by ID.
func (s *Store) DeleteCallQueue(id int64) error {
	_, err := s.db.Exec(`DELETE FROM call_queues WHERE id = ?`, id)
	return err
}

// DeleteConferenceRoom deletes a conference room by ID.
func (s *Store) DeleteConferenceRoom(id int64) error {
	_, err := s.db.Exec(`DELETE FROM conference_rooms WHERE id = ?`, id)
	return err
}
func (s *Store) CreateRingGroup(rg RingGroup) (int64, error) {
	if rg.Strategy == "" {
		rg.Strategy = "simultaneous"
	}
	if rg.RingTimeoutSec <= 0 {
		rg.RingTimeoutSec = 25
	}
	if rg.OverflowType == "" {
		rg.OverflowType = "voicemail"
	}
	res, err := s.db.Exec(`INSERT INTO ring_groups (number, name, strategy, members, ring_timeout_sec, overflow_type, overflow_id, prompt_id, tts_text) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rg.Number, rg.Name, rg.Strategy, rg.Members, rg.RingTimeoutSec, rg.OverflowType, rg.OverflowID, rg.PromptID, rg.TTSText)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListIVRs returns all configured IVR menus.
func (s *Store) ListIVRs() ([]IVR, error) {
	rows, err := s.db.Query(`SELECT id, number, name, prompt_id, tts_text, timeout_sec, options_json, timeout_dest_type, timeout_dest_id FROM ivrs ORDER BY number ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IVR
	for rows.Next() {
		var ivr IVR
		if err := rows.Scan(&ivr.ID, &ivr.Number, &ivr.Name, &ivr.PromptID, &ivr.TTSText, &ivr.TimeoutSec, &ivr.OptionsJSON, &ivr.TimeoutDestType, &ivr.TimeoutDestID); err != nil {
			return nil, err
		}
		out = append(out, ivr)
	}
	return out, rows.Err()
}

// GetIVRByNumber fetches an IVR by its dialable number.
func (s *Store) GetIVRByNumber(number string) (*IVR, error) {
	var ivr IVR
	err := s.db.QueryRow(`SELECT id, number, name, prompt_id, tts_text, timeout_sec, options_json, timeout_dest_type, timeout_dest_id FROM ivrs WHERE number = ?`, number).
		Scan(&ivr.ID, &ivr.Number, &ivr.Name, &ivr.PromptID, &ivr.TTSText, &ivr.TimeoutSec, &ivr.OptionsJSON, &ivr.TimeoutDestType, &ivr.TimeoutDestID)
	if err != nil {
		return nil, err
	}
	return &ivr, nil
}

// CreateIVR inserts a Digital Receptionist IVR.
func (s *Store) CreateIVR(ivr IVR) (int64, error) {
	if ivr.TimeoutSec <= 0 {
		ivr.TimeoutSec = 10
	}
	if ivr.OptionsJSON == "" {
		ivr.OptionsJSON = "{}"
	}
	if ivr.TimeoutDestType == "" {
		ivr.TimeoutDestType = "voicemail"
	}
	res, err := s.db.Exec(`INSERT INTO ivrs (number, name, prompt_id, tts_text, timeout_sec, options_json, timeout_dest_type, timeout_dest_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		ivr.Number, ivr.Name, ivr.PromptID, ivr.TTSText, ivr.TimeoutSec, ivr.OptionsJSON, ivr.TimeoutDestType, ivr.TimeoutDestID)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListCallQueues returns all call queues.
func (s *Store) ListCallQueues() ([]CallQueue, error) {
	rows, err := s.db.Query(`SELECT id, number, name, strategy, moh_prompt_id, tts_text, agents, max_wait_sec, overflow_type, overflow_id, record_calls FROM call_queues ORDER BY number ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CallQueue
	for rows.Next() {
		var q CallQueue
		var recInt int
		if err := rows.Scan(&q.ID, &q.Number, &q.Name, &q.Strategy, &q.MOHPromptID, &q.TTSText, &q.Agents, &q.MaxWaitSec, &q.OverflowType, &q.OverflowID, &recInt); err != nil {
			return nil, err
		}
		q.RecordCalls = recInt == 1
		out = append(out, q)
	}
	return out, rows.Err()
}

// GetCallQueueByNumber fetches a call queue by its dialable number.
func (s *Store) GetCallQueueByNumber(number string) (*CallQueue, error) {
	var q CallQueue
	var recInt int
	err := s.db.QueryRow(`SELECT id, number, name, strategy, moh_prompt_id, tts_text, agents, max_wait_sec, overflow_type, overflow_id, record_calls FROM call_queues WHERE number = ?`, number).
		Scan(&q.ID, &q.Number, &q.Name, &q.Strategy, &q.MOHPromptID, &q.TTSText, &q.Agents, &q.MaxWaitSec, &q.OverflowType, &q.OverflowID, &recInt)
	if err != nil {
		return nil, err
	}
	q.RecordCalls = recInt == 1
	return &q, nil
}

// CreateCallQueue inserts a call queue.
func (s *Store) CreateCallQueue(q CallQueue) (int64, error) {
	if q.Strategy == "" {
		q.Strategy = "ring_all"
	}
	if q.MaxWaitSec <= 0 {
		q.MaxWaitSec = 120
	}
	if q.OverflowType == "" {
		q.OverflowType = "voicemail"
	}
	rec := 0
	if q.RecordCalls {
		rec = 1
	}
	res, err := s.db.Exec(`INSERT INTO call_queues (number, name, strategy, moh_prompt_id, tts_text, agents, max_wait_sec, overflow_type, overflow_id, record_calls) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		q.Number, q.Name, q.Strategy, q.MOHPromptID, q.TTSText, q.Agents, q.MaxWaitSec, q.OverflowType, q.OverflowID, rec)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// InsertVoicemailMessage records a saved voicemail message.
func (s *Store) InsertVoicemailMessage(m VoicemailMessage) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO voicemail_messages (box_id, from_number, file_path, s3_key, s3_url, transcript, duration_sec, heard) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		m.BoxID, m.FromNumber, m.FilePath, m.S3Key, m.S3URL, m.Transcript, m.DurationSec, 0)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// SetVoicemailTranscript updates the STT transcript for a voicemail message.
func (s *Store) SetVoicemailTranscript(id int64, transcript string) error {
	_, err := s.db.Exec(`UPDATE voicemail_messages SET transcript = ? WHERE id = ?`, transcript, id)
	return err
}

// GetVoicemailBox fetches a standalone or personal voicemail box by ID.
func (s *Store) GetVoicemailBox(id int64) (*VoicemailBox, error) {
	var v VoicemailBox
	err := s.db.QueryRow(`SELECT id, name, pin, email_to, email_mode, greeting_path, greeting_mode, greeting_prompt_id, tts_text, created_at FROM voicemail_boxes WHERE id = ?`, id).
		Scan(&v.ID, &v.Name, &v.PIN, &v.EmailTo, &v.EmailMode, &v.GreetingPath, &v.GreetingMode, &v.GreetingPromptID, &v.TTSText, &v.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// MarkVoicemailHeard marks all messages in a box as heard.
func (s *Store) MarkVoicemailHeard(boxID int64) error {
	_, err := s.db.Exec(`UPDATE voicemail_messages SET heard = 1 WHERE box_id = ?`, boxID)
	return err
}

// ListVoicemailMessages returns messages for a standalone voicemail box.
func (s *Store) ListVoicemailMessages(boxID int64) ([]VoicemailMessage, error) {
	rows, err := s.db.Query(`SELECT id, box_id, from_number, file_path, s3_key, s3_url, transcript, duration_sec, heard, created_at FROM voicemail_messages WHERE box_id = ? ORDER BY created_at DESC`, boxID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VoicemailMessage
	for rows.Next() {
		var m VoicemailMessage
		var heardInt int
		if err := rows.Scan(&m.ID, &m.BoxID, &m.FromNumber, &m.FilePath, &m.S3Key, &m.S3URL, &m.Transcript, &m.DurationSec, &heardInt, &m.CreatedAt); err != nil {
			return nil, err
		}
		m.Heard = heardInt == 1
		out = append(out, m)
	}
	return out, rows.Err()
}

// GenerateRandomPIN creates a cryptographically random numeric PIN of length digits.
func GenerateRandomPIN(digits int) string {
	if digits <= 0 {
		digits = 6
	}
	b := make([]byte, digits)
	for i := 0; i < digits; i++ {
		n, err := rand.Int(rand.Reader, big.NewInt(10))
		if err != nil {
			b[i] = '0'
		} else {
			b[i] = byte('0' + n.Int64())
		}
	}
	return string(b)
}

// RotateConferencePINsIfDue rotates any conference room PIN older than 7 days.
func (s *Store) RotateConferencePINsIfDue() error {
	cutoff := time.Now().UTC().Add(-7 * 24 * time.Hour)
	rows, err := s.db.Query(`SELECT id FROM conference_rooms WHERE pin_rotated_at <= ?`, cutoff)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()

	now := time.Now().UTC()
	for _, id := range ids {
		_, _ = s.db.Exec(`UPDATE conference_rooms SET current_pin = ?, pin_rotated_at = ? WHERE id = ?`,
			GenerateRandomPIN(6), now, id)
	}
	return nil
}

// ForceRotateConferencePIN immediately rotates a conference room's PIN.
func (s *Store) ForceRotateConferencePIN(id int64) error {
	_, err := s.db.Exec(`UPDATE conference_rooms SET current_pin = ?, pin_rotated_at = ? WHERE id = ?`,
		GenerateRandomPIN(6), time.Now().UTC(), id)
	return err
}

// ListConferenceRooms returns all named conference rooms (auto-rotating weekly PINs if due).
func (s *Store) ListConferenceRooms() ([]ConferenceRoom, error) {
	_ = s.RotateConferencePINsIfDue()
	rows, err := s.db.Query(`SELECT id, number, name, current_pin, pin_rotated_at, enabled FROM conference_rooms ORDER BY number ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConferenceRoom
	for rows.Next() {
		var c ConferenceRoom
		var en int
		if err := rows.Scan(&c.ID, &c.Number, &c.Name, &c.CurrentPIN, &c.PINRotatedAt, &en); err != nil {
			return nil, err
		}
		c.Enabled = en == 1
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetConferenceRoomByNumber fetches an enabled conference room by its dialable number.
func (s *Store) GetConferenceRoomByNumber(number string) (*ConferenceRoom, error) {
	_ = s.RotateConferencePINsIfDue()
	var c ConferenceRoom
	var en int
	err := s.db.QueryRow(`SELECT id, number, name, current_pin, pin_rotated_at, enabled FROM conference_rooms WHERE number = ? AND enabled = 1`, number).
		Scan(&c.ID, &c.Number, &c.Name, &c.CurrentPIN, &c.PINRotatedAt, &en)
	if err != nil {
		return nil, err
	}
	c.Enabled = en == 1
	return &c, nil
}

// CreateConferenceRoom creates a named conference room with an auto-generated 6-digit weekly PIN.
func (s *Store) CreateConferenceRoom(number, name string) (int64, error) {
	if !IsValid4DigitExtension(number) {
		return 0, fmt.Errorf("conference room number %q must be 4 digits", number)
	}
	res, err := s.db.Exec(`INSERT INTO conference_rooms (number, name, current_pin, pin_rotated_at, enabled) VALUES (?, ?, ?, ?, 1)`,
		number, name, GenerateRandomPIN(6), time.Now().UTC())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// GetLocationByID fetches a location by ID.
func (s *Store) GetLocationByID(id int64) (*Location, error) {
	var l Location
	err := s.db.QueryRow(`SELECT id, name, site_code, timezone, default_caller_id, emergency_cid, receptionist_type, receptionist_id, assigned_dids, schedule_json, holidays_json, routing_json FROM locations WHERE id = ?`, id).
		Scan(&l.ID, &l.Name, &l.SiteCode, &l.Timezone, &l.DefaultCallerID, &l.EmergencyCID, &l.ReceptionistType, &l.ReceptionistID, &l.AssignedDIDs, &l.ScheduleJSON, &l.HolidaysJSON, &l.RoutingJSON)
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// GetLocationBySiteCode fetches a location by its short numeric site code.
func (s *Store) GetLocationBySiteCode(code string) (*Location, error) {
	var l Location
	err := s.db.QueryRow(`SELECT id, name, site_code, timezone, default_caller_id, emergency_cid, receptionist_type, receptionist_id, assigned_dids, schedule_json, holidays_json, routing_json FROM locations WHERE site_code = ?`, code).
		Scan(&l.ID, &l.Name, &l.SiteCode, &l.Timezone, &l.DefaultCallerID, &l.EmergencyCID, &l.ReceptionistType, &l.ReceptionistID, &l.AssignedDIDs, &l.ScheduleJSON, &l.HolidaysJSON, &l.RoutingJSON)
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// GetLocationByDID finds the first location whose AssignedDIDs list contains the given DID.
func (s *Store) GetLocationByDID(did string) (*Location, error) {
	target := strings.TrimPrefix(strings.TrimSpace(did), "+")
	if target == "" {
		return nil, nil
	}
	locs, err := s.ListLocations()
	if err != nil {
		return nil, err
	}
	for i := range locs {
		for _, part := range strings.Split(locs[i].AssignedDIDs, ",") {
			if strings.TrimPrefix(strings.TrimSpace(part), "+") == target {
				return &locs[i], nil
			}
		}
	}
	return nil, nil
}

// SetExtensionLocations replaces the extra accessible locations for a centralized receptionist extension.
func (s *Store) SetExtensionLocations(extensionID int64, locationIDs []int64) error {
	if _, err := s.db.Exec(`DELETE FROM extension_locations WHERE extension_id = ?`, extensionID); err != nil {
		return err
	}
	for _, locID := range locationIDs {
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO extension_locations (extension_id, location_id) VALUES (?, ?)`, extensionID, locID); err != nil {
			return err
		}
	}
	return nil
}

// ListAccessibleLocationIDs returns the extension's primary LocationID plus all locations
// where the extension is assigned as Receptionist (directly or via Ring Group / Call Queue),
// plus any legacy extension_locations grants.
func (s *Store) ListAccessibleLocationIDs(extNumber string) ([]int64, error) {
	ext, err := s.GetExtensionByNumber(extNumber)
	if err != nil {
		return nil, err
	}
	seen := make(map[int64]bool)
	var out []int64
	add := func(id int64) {
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if ext.LocationID != nil {
		add(*ext.LocationID)
	}

	// Derive coverage from Location.Receptionist (direct extension, ring_group, or queue).
	memberRGs := make(map[string]bool)
	if rgs, rgErr := s.ListRingGroups(); rgErr == nil {
		for _, rg := range rgs {
			if csvContains(rg.Members, ext.Number) {
				memberRGs[rg.Number] = true
			}
		}
	}
	memberQueues := make(map[string]bool)
	if qs, qErr := s.ListCallQueues(); qErr == nil {
		for _, q := range qs {
			if csvContains(q.Agents, ext.Number) {
				memberQueues[q.Number] = true
			}
		}
	}
	if locs, lErr := s.ListLocations(); lErr == nil {
		for _, loc := range locs {
			switch loc.ReceptionistType {
			case "extension":
				if strings.TrimSpace(loc.ReceptionistID) == ext.Number {
					add(loc.ID)
				}
			case "ring_group":
				if memberRGs[strings.TrimSpace(loc.ReceptionistID)] {
					add(loc.ID)
				}
			case "queue":
				if memberQueues[strings.TrimSpace(loc.ReceptionistID)] {
					add(loc.ID)
				}
			}
		}
	}

	rows, err := s.db.Query(`SELECT location_id FROM extension_locations WHERE extension_id = ?`, ext.ID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var locID int64
		if err := rows.Scan(&locID); err == nil {
			add(locID)
		}
	}
	return out, rows.Err()
}

func csvContains(csv, target string) bool {
	target = strings.TrimSpace(target)
	if target == "" {
		return false
	}
	for _, part := range strings.Split(csv, ",") {
		if strings.TrimSpace(part) == target {
			return true
		}
	}
	return false
}
