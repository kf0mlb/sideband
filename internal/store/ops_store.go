package store

import (
	"fmt"
	"strings"
	"time"
)

// InsertAuditLog records an administrative action.
func (s *Store) InsertAuditLog(actor, action, target, details string) {
	if actor == "" {
		actor = "admin"
	}
	_, _ = s.db.Exec(`INSERT INTO audit_logs (actor, action, target, details) VALUES (?, ?, ?, ?)`,
		actor, action, target, details)
}

// ListAuditLogs returns the most recent audit log entries.
func (s *Store) ListAuditLogs(limit int) ([]AuditLog, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id, actor, action, target, details, created_at FROM audit_logs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditLog
	for rows.Next() {
		var a AuditLog
		if err := rows.Scan(&a.ID, &a.Actor, &a.Action, &a.Target, &a.Details, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// InsertEventLog records a system or telephony event.
func (s *Store) InsertEventLog(level, category, message string) {
	if level == "" {
		level = "info"
	}
	_, _ = s.db.Exec(`INSERT INTO event_logs (level, category, message) VALUES (?, ?, ?)`, level, category, message)
}

// ListEventLogs returns recent system/telephony events.
func (s *Store) ListEventLogs(limit int) ([]EventLog, error) {
	return s.ListEventLogsFiltered(limit, "", "")
}

// ListEventLogsFiltered returns recent events optionally filtered by category and search query.
func (s *Store) ListEventLogsFiltered(limit int, category, query string) ([]EventLog, error) {
	if limit <= 0 {
		limit = 50
	}
	sqlStr := `SELECT id, level, category, message, created_at FROM event_logs WHERE 1=1`
	var args []any
	if category = strings.TrimSpace(category); category != "" {
		sqlStr += ` AND category = ?`
		args = append(args, category)
	}
	if query = strings.TrimSpace(query); query != "" {
		like := "%" + query + "%"
		sqlStr += ` AND (message LIKE ? OR category LIKE ? OR level LIKE ?)`
		args = append(args, like, like, like)
	}
	sqlStr += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.Query(sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EventLog
	for rows.Next() {
		var e EventLog
		if err := rows.Scan(&e.ID, &e.Level, &e.Category, &e.Message, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// InsertCallRecording stores call recording metadata.
func (s *Store) InsertCallRecording(r CallRecording) error {
	_, err := s.db.Exec(`INSERT INTO call_recordings (call_id, from_number, to_number, file_path, s3_key, s3_url, duration_sec) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		r.CallID, r.FromNumber, r.ToNumber, r.FilePath, r.S3Key, r.S3URL, r.DurationSec)
	return err
}

// ListCallRecordings returns recent call recordings.
func (s *Store) ListCallRecordings(limit int) ([]CallRecording, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id, call_id, from_number, to_number, file_path, s3_key, s3_url, duration_sec, created_at FROM call_recordings ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CallRecording
	for rows.Next() {
		var r CallRecording
		if err := rows.Scan(&r.ID, &r.CallID, &r.FromNumber, &r.ToNumber, &r.FilePath, &r.S3Key, &r.S3URL, &r.DurationSec, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetCallStats aggregates CDR statistics over the past N days.
func (s *Store) GetCallStats(days int) (CallStats, error) {
	if days <= 0 {
		days = 30
	}
	since := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
	var st CallStats
	err := s.db.QueryRow(`
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN disposition = 'answered' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN disposition = 'missed' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN disposition = 'blocked' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN direction = 'inbound' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN direction = 'outbound' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN direction = 'internal' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(duration_sec), 0)
		FROM cdrs WHERE started_at >= ?`, since).
		Scan(&st.TotalCalls, &st.AnsweredCalls, &st.MissedCalls, &st.BlockedCalls,
			&st.InboundCalls, &st.OutboundCalls, &st.InternalCalls, &st.TotalDuration)
	if err != nil {
		return st, err
	}
	if st.AnsweredCalls > 0 {
		st.AvgDurationSec = st.TotalDuration / st.AnsweredCalls
	}
	return st, nil
}

// PruneOldLogs deletes CDRs, audit logs, and event logs older than retainDays.
func (s *Store) PruneOldLogs(retainDays int) (int64, error) {
	if retainDays <= 0 {
		return 0, nil
	}
	cutoff := time.Now().UTC().Add(-time.Duration(retainDays) * 24 * time.Hour)
	var total int64
	for _, q := range []string{
		`DELETE FROM cdrs WHERE started_at < ?`,
		`DELETE FROM audit_logs WHERE created_at < ?`,
		`DELETE FROM event_logs WHERE created_at < ?`,
	} {
		res, err := s.db.Exec(q, cutoff)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}

// ListCDRsForExtension returns recent calls involving the specified extension.
func (s *Store) ListCDRsForExtension(ext string, limit int) ([]CDR, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`
		SELECT id, call_id, direction, from_number, to_number, did_called, route_path, ivr_option, answered_by, hangup_by,
		       trunk_name, started_at, answered_at, ended_at, duration_sec, disposition,
		       COALESCE((SELECT id FROM call_recordings cr WHERE cr.call_id = cdrs.call_id ORDER BY cr.id DESC LIMIT 1), 0)
		FROM cdrs WHERE from_number = ? OR to_number = ? OR answered_by = ? ORDER BY started_at DESC LIMIT ?`, ext, ext, ext, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CDR
	for rows.Next() {
		var c CDR
		if err := rows.Scan(&c.ID, &c.CallID, &c.Direction, &c.FromNumber, &c.ToNumber, &c.DIDCalled, &c.RoutePath, &c.IVROption, &c.AnsweredBy, &c.HangupBy, &c.TrunkName, &c.StartedAt, &c.AnsweredAt, &c.EndedAt, &c.DurationSec, &c.Disposition, &c.RecordingID); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DeleteVoicemailMessage removes a voicemail message belonging to boxID.
func (s *Store) DeleteVoicemailMessage(id, boxID int64) error {
	_, err := s.db.Exec(`DELETE FROM voicemail_messages WHERE id = ? AND box_id = ?`, id, boxID)
	return err
}

// UpdatePersonalSettings updates a user's mobile number, presence, forwarding, and optional VM PIN.
func (s *Store) UpdatePersonalSettings(extNum, mobile, presence, fwdNoAns, fwdBusy, vmPIN string) error {
	if presence == "" {
		presence = "available"
	}
	if _, err := s.db.Exec(`UPDATE extensions SET mobile_number = ?, presence_status = ?, forward_no_answer = ?, forward_busy = ? WHERE number = ?`,
		mobile, presence, fwdNoAns, fwdBusy, extNum); err != nil {
		return err
	}
	if vmPIN != "" {
		if ext, err := s.GetExtensionByNumber(extNum); err == nil && ext.VoicemailBoxID != nil {
			_, _ = s.db.Exec(`UPDATE voicemail_boxes SET pin = ? WHERE id = ?`, vmPIN, *ext.VoicemailBoxID)
		}
	}
	return nil
}

// UpdateMySettings updates a user's self-service profile, default DID, status forwarding, and schedule.
func (s *Store) UpdateMySettings(extNum, firstName, lastName, email, mobile, outboundCID, presence, forwardingJSON, scheduleJSON string) error {
	if presence == "" {
		presence = "available"
	}
	callerID := strings.TrimSpace(firstName + " " + lastName)
	_, err := s.db.Exec(`
		UPDATE extensions
		SET first_name = ?, last_name = ?, caller_id = CASE WHEN ? != '' THEN ? ELSE caller_id END,
		    email = ?, mobile_number = ?, outbound_cid = ?, presence_status = ?,
		    forwarding_json = ?, schedule_json = ?
		WHERE number = ?`,
		firstName, lastName, callerID, callerID, email, mobile, outboundCID, presence, forwardingJSON, scheduleJSON, extNum)
	return err
}

// CreateSpeedDial inserts or updates a dialable speed-dial code.
func (s *Store) CreateSpeedDial(sd SpeedDial) (int64, error) {
	code := strings.TrimSpace(sd.Code)
	if code == "" || strings.TrimSpace(sd.Destination) == "" {
		return 0, fmt.Errorf("speed dial code and destination are required")
	}
	if !strings.HasPrefix(code, "*") {
		code = "*" + code
	}
	res, err := s.db.Exec(`
		INSERT INTO speed_dials (code, owner_ext, destination, label)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(code, owner_ext) DO UPDATE SET destination = excluded.destination, label = excluded.label`,
		code, strings.TrimSpace(sd.OwnerExt), strings.TrimSpace(sd.Destination), strings.TrimSpace(sd.Label))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListSpeedDials returns system-wide and optional personal speed dials.
func (s *Store) ListSpeedDials(ownerExt string) ([]SpeedDial, error) {
	rows, err := s.db.Query(`
		SELECT id, code, owner_ext, destination, label
		FROM speed_dials
		WHERE owner_ext = '' OR owner_ext = ?
		ORDER BY owner_ext DESC, code ASC`, strings.TrimSpace(ownerExt))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SpeedDial
	for rows.Next() {
		var sd SpeedDial
		if err := rows.Scan(&sd.ID, &sd.Code, &sd.OwnerExt, &sd.Destination, &sd.Label); err != nil {
			return nil, err
		}
		out = append(out, sd)
	}
	return out, rows.Err()
}

// ResolveSpeedDial looks up a dialable speed-dial code, preferring personal entries over system-wide.
func (s *Store) ResolveSpeedDial(ownerExt, code string) (*SpeedDial, error) {
	var sd SpeedDial
	err := s.db.QueryRow(`
		SELECT id, code, owner_ext, destination, label
		FROM speed_dials
		WHERE code = ? AND (owner_ext = ? OR owner_ext = '')
		ORDER BY CASE WHEN owner_ext = ? THEN 0 ELSE 1 END
		LIMIT 1`, strings.TrimSpace(code), strings.TrimSpace(ownerExt), strings.TrimSpace(ownerExt)).
		Scan(&sd.ID, &sd.Code, &sd.OwnerExt, &sd.Destination, &sd.Label)
	if err != nil {
		return nil, err
	}
	return &sd, nil
}

// GetSpeedDial looks up a speed dial by ID.
func (s *Store) GetSpeedDial(id int64) (*SpeedDial, error) {
	var sd SpeedDial
	err := s.db.QueryRow(`SELECT id, code, owner_ext, destination, label FROM speed_dials WHERE id = ?`, id).
		Scan(&sd.ID, &sd.Code, &sd.OwnerExt, &sd.Destination, &sd.Label)
	if err != nil {
		return nil, err
	}
	return &sd, nil
}

// DeleteSpeedDial removes a speed dial by ID.
func (s *Store) DeleteSpeedDial(id int64) error {
	_, err := s.db.Exec(`DELETE FROM speed_dials WHERE id = ?`, id)
	return err
}
