package store

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"golang.org/x/crypto/bcrypt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store wraps SQLite persistence in WAL mode.
type Store struct {
	db *sql.DB
}

// Open opens (or creates) the SQLite database, enables WAL + foreign keys, and runs migrations.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// SQLite WAL allows concurrent readers with a single writer; keep pool small and safe.
	db.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA synchronous=NORMAL;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			db.Close()
			return nil, fmt.Errorf("exec %s: %w", p, err)
		}
	}

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.seedDefaults(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.backfillAuthIDs(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.separateLegacyWebPasswords(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.seedProvisioningDefaults(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying database connection.
func (s *Store) Close() error {
	return s.db.Close()
}

// BackupTo creates a consistent, WAL-safe snapshot of the SQLite database in backupDir using VACUUM INTO.
func (s *Store) BackupTo(backupDir string) (string, error) {
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return "", fmt.Errorf("create backup dir: %w", err)
	}
	name := fmt.Sprintf("sideband-%s.db", time.Now().UTC().Format("20060102-150405.000"))
	dst := filepath.Join(backupDir, name)
	if _, err := s.db.Exec(`VACUUM INTO ?`, dst); err != nil {
		return "", fmt.Errorf("vacuum into backup: %w", err)
	}
	_ = os.Chmod(dst, 0o600)
	return dst, nil
}

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS locations (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	site_code TEXT NOT NULL DEFAULT '01',
	timezone TEXT NOT NULL DEFAULT 'America/Chicago',
	default_caller_id TEXT NOT NULL DEFAULT '',
	emergency_cid TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS voicemail_boxes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	pin TEXT NOT NULL DEFAULT '1234',
	email_to TEXT NOT NULL DEFAULT '',
	greeting_path TEXT NOT NULL DEFAULT '',
	tts_text TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	email TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL DEFAULT 'user',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS extensions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	number TEXT NOT NULL UNIQUE,
	first_name TEXT NOT NULL DEFAULT '',
	last_name TEXT NOT NULL DEFAULT '',
	email TEXT NOT NULL DEFAULT '',
	mobile_number TEXT NOT NULL DEFAULT '',
	assigned_did TEXT NOT NULL DEFAULT '',
	outbound_cid TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL DEFAULT 'user',
	user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
	location_id INTEGER REFERENCES locations(id) ON DELETE SET NULL,
	sip_secret TEXT NOT NULL,
	caller_id TEXT NOT NULL DEFAULT '',
	max_contacts INTEGER NOT NULL DEFAULT 5,
	voicemail_box_id INTEGER REFERENCES voicemail_boxes(id) ON DELETE SET NULL,
	record_calls INTEGER NOT NULL DEFAULT 0,
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS trunks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	host TEXT NOT NULL,
	port INTEGER NOT NULL DEFAULT 5060,
	transport TEXT NOT NULL DEFAULT 'udp',
	username TEXT NOT NULL DEFAULT '',
	password TEXT NOT NULL DEFAULT '',
	from_domain TEXT NOT NULL DEFAULT '',
	default_cid TEXT NOT NULL DEFAULT '',
	codecs TEXT NOT NULL DEFAULT 'PCMU,PCMA',
	is_sbc_gateway INTEGER NOT NULL DEFAULT 0,
	secure_rtp INTEGER NOT NULL DEFAULT 0,
	default_dest_type TEXT NOT NULL DEFAULT '',
	default_dest_id TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS country_rules (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	country_code TEXT NOT NULL,
	action TEXT NOT NULL DEFAULT 'allow',
	description TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS cid_blacklist (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	pattern TEXT NOT NULL UNIQUE,
	reason TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS inbound_cid_rules (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	cid_pattern TEXT NOT NULL,
	did_pattern TEXT NOT NULL DEFAULT '*',
	rewrite_name TEXT NOT NULL DEFAULT '',
	rewrite_number TEXT NOT NULL DEFAULT '',
	destination_type TEXT NOT NULL DEFAULT '',
	destination_id TEXT NOT NULL DEFAULT '',
	priority INTEGER NOT NULL DEFAULT 100,
	enabled INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS departments (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	location_id INTEGER REFERENCES locations(id) ON DELETE SET NULL,
	hours_json TEXT NOT NULL DEFAULT '[]',
	holidays_json TEXT NOT NULL DEFAULT '[]'
);

CREATE TABLE IF NOT EXISTS audio_prompts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	file_path TEXT NOT NULL,
	kind TEXT NOT NULL DEFAULT 'prompt'
);

CREATE TABLE IF NOT EXISTS ring_groups (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	number TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	strategy TEXT NOT NULL DEFAULT 'simultaneous',
	members TEXT NOT NULL DEFAULT '',
	ring_timeout_sec INTEGER NOT NULL DEFAULT 25,
	overflow_type TEXT NOT NULL DEFAULT 'voicemail',
	overflow_id TEXT NOT NULL DEFAULT '',
	prompt_id INTEGER REFERENCES audio_prompts(id) ON DELETE SET NULL,
	tts_text TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS ivrs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	number TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	prompt_id INTEGER REFERENCES audio_prompts(id) ON DELETE SET NULL,
	tts_text TEXT NOT NULL DEFAULT '',
	timeout_sec INTEGER NOT NULL DEFAULT 10,
	options_json TEXT NOT NULL DEFAULT '{}',
	timeout_dest_type TEXT NOT NULL DEFAULT 'voicemail',
	timeout_dest_id TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS call_queues (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	number TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	strategy TEXT NOT NULL DEFAULT 'ring_all',
	moh_prompt_id INTEGER REFERENCES audio_prompts(id) ON DELETE SET NULL,
	tts_text TEXT NOT NULL DEFAULT '',
	agents TEXT NOT NULL DEFAULT '',
	max_wait_sec INTEGER NOT NULL DEFAULT 120,
	overflow_type TEXT NOT NULL DEFAULT 'voicemail',
	overflow_id TEXT NOT NULL DEFAULT '',
	record_calls INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS voicemail_messages (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	box_id INTEGER NOT NULL REFERENCES voicemail_boxes(id) ON DELETE CASCADE,
	from_number TEXT NOT NULL,
	file_path TEXT NOT NULL,
	s3_key TEXT NOT NULL DEFAULT '',
	s3_url TEXT NOT NULL DEFAULT '',
	duration_sec INTEGER NOT NULL DEFAULT 0,
	heard INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS conference_rooms (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	number TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL UNIQUE,
	current_pin TEXT NOT NULL,
	pin_rotated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	enabled INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS inbound_routes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	did_pattern TEXT NOT NULL,
	trunk_id INTEGER REFERENCES trunks(id) ON DELETE SET NULL,
	location_id INTEGER REFERENCES locations(id) ON DELETE SET NULL,
	destination_type TEXT NOT NULL,
	destination_id TEXT NOT NULL,
	priority INTEGER NOT NULL DEFAULT 100,
	enabled INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS extension_locations (
	extension_id INTEGER NOT NULL REFERENCES extensions(id) ON DELETE CASCADE,
	location_id INTEGER NOT NULL REFERENCES locations(id) ON DELETE CASCADE,
	PRIMARY KEY (extension_id, location_id)
);

CREATE TABLE IF NOT EXISTS phone_templates (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	vendor TEXT NOT NULL DEFAULT 'yealink',
	model TEXT NOT NULL DEFAULT 'T54W',
	config_body TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS provisioned_phones (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	mac TEXT NOT NULL UNIQUE,
	vendor TEXT NOT NULL DEFAULT 'yealink',
	model TEXT NOT NULL DEFAULT 'T54W',
	extension_id INTEGER NOT NULL REFERENCES extensions(id) ON DELETE CASCADE,
	template_id INTEGER NOT NULL REFERENCES phone_templates(id) ON DELETE RESTRICT,
	blf_keys_json TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS email_templates (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	event_type TEXT NOT NULL,
	subject TEXT NOT NULL,
	body TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS phonebook_entries (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	owner_ext TEXT NOT NULL DEFAULT '',
	first_name TEXT NOT NULL,
	last_name TEXT NOT NULL DEFAULT '',
	company TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	department TEXT NOT NULL DEFAULT '',
	phone_number TEXT NOT NULL,
	mobile_number TEXT NOT NULL DEFAULT '',
	fax_number TEXT NOT NULL DEFAULT '',
	extension TEXT NOT NULL DEFAULT '',
	email TEXT NOT NULL DEFAULT '',
	location_id INTEGER REFERENCES locations(id) ON DELETE SET NULL
);

CREATE TABLE IF NOT EXISTS ip_rules (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	cidr TEXT NOT NULL UNIQUE,
	action TEXT NOT NULL DEFAULT 'block',
	description TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS audit_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	actor TEXT NOT NULL DEFAULT 'admin',
	action TEXT NOT NULL,
	target TEXT NOT NULL DEFAULT '',
	details TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS event_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	level TEXT NOT NULL DEFAULT 'info',
	category TEXT NOT NULL DEFAULT 'system',
	message TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS call_recordings (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	call_id TEXT NOT NULL,
	from_number TEXT NOT NULL,
	to_number TEXT NOT NULL,
	file_path TEXT NOT NULL,
	s3_key TEXT NOT NULL DEFAULT '',
	s3_url TEXT NOT NULL DEFAULT '',
	duration_sec INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS speed_dials (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	code TEXT NOT NULL,
	owner_ext TEXT NOT NULL DEFAULT '',
	destination TEXT NOT NULL,
	label TEXT NOT NULL DEFAULT '',
	UNIQUE(code, owner_ext)
);

CREATE TABLE IF NOT EXISTS outbound_routes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	pattern TEXT NOT NULL,
	trunk_id INTEGER NOT NULL REFERENCES trunks(id) ON DELETE CASCADE,
	strip_digits INTEGER NOT NULL DEFAULT 0,
	prepend TEXT NOT NULL DEFAULT '',
	priority INTEGER NOT NULL DEFAULT 100,
	enabled INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS cdrs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	call_id TEXT NOT NULL,
	direction TEXT NOT NULL,
	from_number TEXT NOT NULL,
	to_number TEXT NOT NULL,
	did_called TEXT NOT NULL DEFAULT '',
	route_path TEXT NOT NULL DEFAULT '',
	ivr_option TEXT NOT NULL DEFAULT '',
	answered_by TEXT NOT NULL DEFAULT '',
	hangup_by TEXT NOT NULL DEFAULT '',
	trunk_name TEXT NOT NULL DEFAULT '',
	started_at DATETIME NOT NULL,
	answered_at DATETIME,
	ended_at DATETIME,
	duration_sec INTEGER NOT NULL DEFAULT 0,
	disposition TEXT NOT NULL DEFAULT 'failed'
);
CREATE INDEX IF NOT EXISTS idx_cdrs_started_at ON cdrs(started_at DESC);

CREATE TABLE IF NOT EXISTS dids (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	number TEXT NOT NULL UNIQUE,
	label TEXT NOT NULL DEFAULT '',
	trunk_id INTEGER REFERENCES trunks(id) ON DELETE SET NULL,
	target_type TEXT NOT NULL DEFAULT '',
	target_id TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS extension_dids (
	extension_id INTEGER NOT NULL REFERENCES extensions(id) ON DELETE CASCADE,
	did_id INTEGER NOT NULL REFERENCES dids(id) ON DELETE CASCADE,
	PRIMARY KEY (extension_id, did_id)
);
`
	_, err := s.db.Exec(schema)
	if err != nil {
		return err
	}
	// Best-effort additive migration for existing dev DBs.
	_, _ = s.db.Exec(`ALTER TABLE trunks ADD COLUMN is_sbc_gateway INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE trunks ADD COLUMN default_cid TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE trunks ADD COLUMN origination_cidrs TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE trunks ADD COLUMN secure_rtp INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE trunks ADD COLUMN default_dest_type TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE trunks ADD COLUMN default_dest_id TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE outbound_routes ADD COLUMN from_extensions TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE outbound_routes ADD COLUMN number_length INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE outbound_routes ADD COLUMN failover_trunk_id INTEGER REFERENCES trunks(id) ON DELETE SET NULL`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN auth_id TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN presence_status TEXT NOT NULL DEFAULT 'available'`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN forward_no_answer TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN forward_busy TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE locations ADD COLUMN site_code TEXT NOT NULL DEFAULT '01'`)
	_, _ = s.db.Exec(`ALTER TABLE inbound_routes ADD COLUMN location_id INTEGER REFERENCES locations(id) ON DELETE SET NULL`)
	_, _ = s.db.Exec(`ALTER TABLE inbound_routes ADD COLUMN trunk_id INTEGER REFERENCES trunks(id) ON DELETE SET NULL`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN first_name TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN last_name TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN email TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN mobile_number TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN assigned_did TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN outbound_cid TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN role TEXT NOT NULL DEFAULT 'user'`)
	_, _ = s.db.Exec(`ALTER TABLE phonebook_entries ADD COLUMN owner_ext TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE phonebook_entries ADD COLUMN title TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE phonebook_entries ADD COLUMN department TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE phonebook_entries ADD COLUMN mobile_number TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE phonebook_entries ADD COLUMN fax_number TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN record_calls INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE call_queues ADD COLUMN record_calls INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE cdrs ADD COLUMN did_called TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE cdrs ADD COLUMN route_path TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE cdrs ADD COLUMN ivr_option TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE cdrs ADD COLUMN answered_by TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE cdrs ADD COLUMN hangup_by TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE call_recordings ADD COLUMN s3_url TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE voicemail_messages ADD COLUMN s3_key TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE voicemail_messages ADD COLUMN s3_url TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE voicemail_boxes ADD COLUMN tts_text TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE ring_groups ADD COLUMN prompt_id INTEGER REFERENCES audio_prompts(id) ON DELETE SET NULL`)
	_, _ = s.db.Exec(`ALTER TABLE ring_groups ADD COLUMN tts_text TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE ivrs ADD COLUMN tts_text TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE call_queues ADD COLUMN tts_text TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN forwarding_json TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN schedule_json TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN blf_keys_json TEXT NOT NULL DEFAULT '[]'`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN voicemail_enabled INTEGER NOT NULL DEFAULT 1`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN record_calls_mode TEXT NOT NULL DEFAULT 'off'`)
	_, _ = s.db.Exec(`ALTER TABLE voicemail_boxes ADD COLUMN email_mode TEXT NOT NULL DEFAULT 'attach_delete'`)
	_, _ = s.db.Exec(`ALTER TABLE voicemail_boxes ADD COLUMN greeting_mode TEXT NOT NULL DEFAULT 'tts'`)
	_, _ = s.db.Exec(`ALTER TABLE voicemail_boxes ADD COLUMN greeting_prompt_id INTEGER REFERENCES audio_prompts(id) ON DELETE SET NULL`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN web_password_hash TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN totp_secret TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE extensions ADD COLUMN totp_enabled INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE voicemail_messages ADD COLUMN transcript TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE locations ADD COLUMN assigned_dids TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE locations ADD COLUMN schedule_json TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE locations ADD COLUMN holidays_json TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE locations ADD COLUMN routing_json TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE locations ADD COLUMN receptionist_type TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE locations ADD COLUMN receptionist_id TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE dids ADD COLUMN target_type TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE dids ADD COLUMN target_id TEXT NOT NULL DEFAULT ''`)
	// Ensure at least one system_owner exists for initial login (1001).
	var ownerCount int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM extensions WHERE role = 'system_owner'`).Scan(&ownerCount); err == nil && ownerCount == 0 {
		_, _ = s.db.Exec(`UPDATE extensions SET role = 'system_owner' WHERE number = '1001'`)
	}
	// Backfill DIDs and extension assignments from existing concrete inbound routes.
	if rows, rErr := s.db.Query(`SELECT did_pattern, name, destination_type, destination_id, trunk_id FROM inbound_routes`); rErr == nil {
		type irRow struct {
			did, name, dt, di string
			tid               *int64
		}
		var list []irRow
		for rows.Next() {
			var r irRow
			if err := rows.Scan(&r.did, &r.name, &r.dt, &r.di, &r.tid); err == nil {
				list = append(list, r)
			}
		}
		rows.Close()
		for _, r := range list {
			s.SyncDIDFromInboundRoute(r.did, r.name, r.dt, r.di, r.tid)
		}
	}
	return nil
}

func (s *Store) seedDefaults() error {
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM extensions`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	locRes, err := s.db.Exec(`INSERT INTO locations (name, timezone) VALUES ('HQ', 'America/Chicago')`)
	if err != nil {
		return err
	}
	locID, _ := locRes.LastInsertId()

	vmRes, err := s.db.Exec(`INSERT INTO voicemail_boxes (name, pin) VALUES ('General Reception VM', '1234')`)
	if err != nil {
		return err
	}
	vmID, _ := vmRes.LastInsertId()

	u1, err := s.db.Exec(`INSERT INTO users (name, email, role) VALUES ('Alice Admin', 'alice@sideband.local', 'admin')`)
	if err != nil {
		return err
	}
	u1ID, _ := u1.LastInsertId()

	u2, err := s.db.Exec(`INSERT INTO users (name, email, role) VALUES ('Bob Test', 'bob@sideband.local', 'user')`)
	if err != nil {
		return err
	}
	u2ID, _ := u2.LastInsertId()

	_, err = s.db.Exec(`
		INSERT INTO extensions (number, first_name, last_name, email, role, user_id, location_id, sip_secret, caller_id, max_contacts, voicemail_box_id, enabled)
		VALUES
		('1001', 'Alice', 'Admin', 'alice@sideband.local', 'system_owner', ?, ?, 'secret1001', 'Alice Admin', 5, ?, 1),
		('1002', 'Bob', 'Test', 'bob@sideband.local', 'user', ?, ?, 'secret1002', 'Bob Test', 5, ?, 1)
	`, u1ID, locID, vmID, u2ID, locID, vmID)
	return err
}

// GetExtensionByNumber fetches an enabled extension by its dialable number.
func (s *Store) GetExtensionByNumber(number string) (*Extension, error) {
	row := s.db.QueryRow(`
		SELECT e.id, e.number, e.first_name, e.last_name, e.email, e.mobile_number, e.assigned_did, e.outbound_cid, e.role,
		       e.user_id, e.location_id, e.sip_secret, e.auth_id, e.web_password_hash, e.totp_secret, e.totp_enabled, e.caller_id,
		       e.max_contacts, e.voicemail_box_id, e.presence_status, e.forward_no_answer, e.forward_busy,
		       e.forwarding_json, e.schedule_json, e.blf_keys_json, e.voicemail_enabled, e.record_calls_mode, e.record_calls, e.enabled, e.created_at,
		       COALESCE(u.name, ''), COALESCE(l.name, '')
		FROM extensions e
		LEFT JOIN users u ON u.id = e.user_id
		LEFT JOIN locations l ON l.id = e.location_id
		WHERE e.number = ?`, number)
	var ext Extension
	var totpEnabledInt, vmEnabledInt, recInt, enabledInt int
	err := row.Scan(
		&ext.ID, &ext.Number, &ext.FirstName, &ext.LastName, &ext.Email, &ext.MobileNumber, &ext.AssignedDID, &ext.OutboundCID, &ext.Role,
		&ext.UserID, &ext.LocationID, &ext.SIPSecret, &ext.AuthID, &ext.WebPasswordHash, &ext.TOTPSecret, &totpEnabledInt,
		&ext.CallerID, &ext.MaxContacts, &ext.VoicemailBoxID, &ext.PresenceStatus, &ext.ForwardNoAnswer, &ext.ForwardBusy,
		&ext.ForwardingJSON, &ext.ScheduleJSON, &ext.BLFKeysJSON, &vmEnabledInt, &ext.RecordCallsMode, &recInt, &enabledInt, &ext.CreatedAt,
		&ext.UserName, &ext.LocationName,
	)
	if err != nil {
		return nil, err
	}
	ext.TOTPEnabled = totpEnabledInt == 1
	ext.VoicemailEnabled = vmEnabledInt == 1
	ext.RecordCalls = recInt == 1
	if ext.RecordCallsMode == "" {
		if ext.RecordCalls {
			ext.RecordCallsMode = "all"
		} else {
			ext.RecordCallsMode = "off"
		}
	}
	ext.Enabled = enabledInt == 1
	return &ext, nil
}

// GetExtensionByID fetches an extension by its primary key ID.
func (s *Store) GetExtensionByID(id int64) (*Extension, error) {
	var num string
	if err := s.db.QueryRow(`SELECT number FROM extensions WHERE id = ?`, id).Scan(&num); err != nil {
		return nil, err
	}
	return s.GetExtensionByNumber(num)
}

// SetExtensionWebPassword updates the bcrypt-hashed web login password for an extension.
func (s *Store) SetExtensionWebPassword(number, hash string) error {
	_, err := s.db.Exec(`UPDATE extensions SET web_password_hash = ? WHERE number = ?`, hash, number)
	return err
}

// SetExtensionSIPSecret rotates the SIP authentication secret for an extension by ID.
func (s *Store) SetExtensionSIPSecret(id int64, secret string) error {
	_, err := s.db.Exec(`UPDATE extensions SET sip_secret = ? WHERE id = ?`, secret, id)
	return err
}

// SetExtensionTOTP updates the TOTP secret and enabled state for an extension.
func (s *Store) SetExtensionTOTP(number, secret string, enabled bool) error {
	en := 0
	if enabled {
		en = 1
	}
	_, err := s.db.Exec(`UPDATE extensions SET totp_secret = ?, totp_enabled = ? WHERE number = ?`, secret, en, number)
	return err
}

// SetExtensionForwardNoAnswer sets or clears the forward-no-answer/unconditional target for an extension.
func (s *Store) SetExtensionForwardNoAnswer(number, target string) error {
	_, err := s.db.Exec(`UPDATE extensions SET forward_no_answer = ? WHERE number = ?`, target, number)
	return err
}

// ListExtensions returns all extensions ordered by number.
func (s *Store) ListExtensions() ([]Extension, error) {
	rows, err := s.db.Query(`
		SELECT e.id, e.number, e.first_name, e.last_name, e.email, e.mobile_number, e.assigned_did, e.outbound_cid, e.role,
		       e.user_id, e.location_id, e.sip_secret, e.auth_id, e.web_password_hash, e.totp_secret, e.totp_enabled, e.caller_id,
		       e.max_contacts, e.voicemail_box_id, e.presence_status, e.forward_no_answer, e.forward_busy,
		       e.forwarding_json, e.schedule_json, e.blf_keys_json, e.voicemail_enabled, e.record_calls_mode, e.record_calls, e.enabled, e.created_at,
		       COALESCE(u.name, ''), COALESCE(l.name, '')
		FROM extensions e
		LEFT JOIN users u ON u.id = e.user_id
		LEFT JOIN locations l ON l.id = e.location_id
		ORDER BY e.number ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Extension
	for rows.Next() {
		var ext Extension
		var totpEnabledInt, vmEnabledInt, recInt, enabledInt int
		if err := rows.Scan(
			&ext.ID, &ext.Number, &ext.FirstName, &ext.LastName, &ext.Email, &ext.MobileNumber, &ext.AssignedDID, &ext.OutboundCID, &ext.Role,
			&ext.UserID, &ext.LocationID, &ext.SIPSecret, &ext.AuthID, &ext.WebPasswordHash, &ext.TOTPSecret, &totpEnabledInt,
			&ext.CallerID, &ext.MaxContacts, &ext.VoicemailBoxID, &ext.PresenceStatus, &ext.ForwardNoAnswer, &ext.ForwardBusy,
			&ext.ForwardingJSON, &ext.ScheduleJSON, &ext.BLFKeysJSON, &vmEnabledInt, &ext.RecordCallsMode, &recInt, &enabledInt, &ext.CreatedAt,
			&ext.UserName, &ext.LocationName,
		); err != nil {
			return nil, err
		}
		ext.TOTPEnabled = totpEnabledInt == 1
		ext.VoicemailEnabled = vmEnabledInt == 1
		ext.RecordCalls = recInt == 1
		if ext.RecordCallsMode == "" {
			if ext.RecordCalls {
				ext.RecordCallsMode = "all"
			} else {
				ext.RecordCallsMode = "off"
			}
		}
		ext.Enabled = enabledInt == 1
		out = append(out, ext)
	}
	return out, rows.Err()
}

// CreateExtension inserts a new 4-digit extension and auto-creates an inbound DID route if AssignedDID is set.
func (s *Store) CreateExtension(ext Extension) (int64, error) {
	if !IsValid4DigitExtension(ext.Number) {
		return 0, fmt.Errorf("extension number %q must be exactly 4 digits (1000-9999)", ext.Number)
	}
	if ext.Role == "" {
		ext.Role = "user"
	}
	if ext.CallerID == "" && (ext.FirstName != "" || ext.LastName != "") {
		ext.CallerID = strings.TrimSpace(ext.FirstName + " " + ext.LastName)
	}
	if ext.MaxContacts <= 0 {
		ext.MaxContacts = 5
	}
	vmEnabled := 1
	if !ext.VoicemailEnabled {
		vmEnabled = 0
	}
	if ext.RecordCallsMode == "" {
		if ext.RecordCalls {
			ext.RecordCallsMode = "all"
		} else {
			ext.RecordCallsMode = "off"
		}
	}
	rec := 0
	if ext.RecordCallsMode == "all" || ext.RecordCallsMode == "external" {
		rec = 1
	}
	enabled := 0
	if ext.Enabled {
		enabled = 1
	}
	if strings.TrimSpace(ext.AuthID) == "" {
		id, gErr := s.newUniqueAuthID(0, ext.Number)
		if gErr != nil {
			return 0, gErr
		}
		ext.AuthID = id
	}
	if err := s.validateAuthID(ext.AuthID, 0, ext.Number); err != nil {
		return 0, err
	}
	var authClash int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM extensions WHERE auth_id = ?`, ext.Number).Scan(&authClash); err == nil && authClash > 0 {
		return 0, fmt.Errorf("extension number %q is already used as another extension's SIP auth ID", ext.Number)
	}
	res, err := s.db.Exec(`
		INSERT INTO extensions (number, first_name, last_name, email, mobile_number, assigned_did, outbound_cid, role, user_id, location_id, sip_secret, auth_id, web_password_hash, caller_id, max_contacts, voicemail_box_id, forwarding_json, schedule_json, voicemail_enabled, record_calls_mode, record_calls, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ext.Number, ext.FirstName, ext.LastName, ext.Email, ext.MobileNumber, ext.AssignedDID, ext.OutboundCID, ext.Role,
		ext.UserID, ext.LocationID, ext.SIPSecret, ext.AuthID, ext.WebPasswordHash, ext.CallerID, ext.MaxContacts, ext.VoicemailBoxID, ext.ForwardingJSON, ext.ScheduleJSON, vmEnabled, ext.RecordCallsMode, rec, enabled)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	// Auto-create a personal voicemail box for new user extensions if none was explicitly selected.
	if ext.VoicemailBoxID == nil {
		s.ensurePersonalVoicemailBox(id, ext.Number, ext.CallerID, ext.Email)
	}
	if ext.AssignedDID != "" {
		_, _ = s.CreateInboundRoute(InboundRoute{
			Name:            "DID -> Ext " + ext.Number,
			DIDPattern:      ext.AssignedDID,
			LocationID:      ext.LocationID,
			DestinationType: "extension",
			DestinationID:   ext.Number,
			Priority:        50,
			Enabled:         true,
		})
	}
	return id, nil
}

func random6DigitPIN() string {
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		return "482910"
	}
	n := (int(b[0])<<16 | int(b[1])<<8 | int(b[2])) % 900000
	return fmt.Sprintf("%06d", 100000+n)
}

func (s *Store) ensurePersonalVoicemailBox(extID int64, extNumber, callerID, email string) {
	if extNumber == "" {
		_ = s.db.QueryRow(`SELECT number FROM extensions WHERE id = ?`, extID).Scan(&extNumber)
	}
	if extNumber == "" {
		return
	}
	vmName := fmt.Sprintf("Ext %s VM", extNumber)
	if callerID != "" {
		vmName = fmt.Sprintf("%s (%s) VM", callerID, extNumber)
	}
	if vmID, vmErr := s.CreateVoicemailBox(VoicemailBox{
		Name:      vmName,
		PIN:       random6DigitPIN(),
		EmailTo:   email,
		EmailMode: "attach_delete",
	}); vmErr == nil && vmID > 0 {
		_, _ = s.db.Exec(`UPDATE extensions SET voicemail_box_id = ? WHERE id = ?`, vmID, extID)
		return
	}
	// If a box with that name already exists, link it.
	var existingID int64
	if err := s.db.QueryRow(`SELECT id FROM voicemail_boxes WHERE name = ?`, vmName).Scan(&existingID); err == nil && existingID > 0 {
		_, _ = s.db.Exec(`UPDATE extensions SET voicemail_box_id = ? WHERE id = ?`, existingID, extID)
	}
}

// UpdateExtension updates an existing user extension's profile, DID, and CID settings.
func (s *Store) UpdateExtension(ext Extension) error {
	if ext.CallerID == "" && (ext.FirstName != "" || ext.LastName != "") {
		ext.CallerID = strings.TrimSpace(ext.FirstName + " " + ext.LastName)
	}
	if ext.RecordCallsMode == "" {
		if ext.RecordCalls {
			ext.RecordCallsMode = "all"
		} else {
			ext.RecordCallsMode = "off"
		}
	}
	rec := 0
	if ext.RecordCallsMode == "all" || ext.RecordCallsMode == "external" {
		rec = 1
	}
	vmEnabled := 1
	if !ext.VoicemailEnabled {
		vmEnabled = 0
	}
	blfJSON := strings.TrimSpace(ext.BLFKeysJSON)
	if blfJSON == "" {
		blfJSON = "[]"
	}
	var curNumber string
	if err := s.db.QueryRow(`SELECT number FROM extensions WHERE id = ?`, ext.ID).Scan(&curNumber); err != nil {
		return err
	}
	if strings.TrimSpace(ext.AuthID) == "" {
		var cur string
		_ = s.db.QueryRow(`SELECT auth_id FROM extensions WHERE id = ?`, ext.ID).Scan(&cur)
		if strings.TrimSpace(cur) == "" {
			var gErr error
			if cur, gErr = s.newUniqueAuthID(ext.ID, curNumber); gErr != nil {
				return gErr
			}
		}
		ext.AuthID = cur
	}
	if err := s.validateAuthID(ext.AuthID, ext.ID, curNumber); err != nil {
		return err
	}
	_, err := s.db.Exec(`
		UPDATE extensions
		SET first_name = ?, last_name = ?, email = ?, mobile_number = ?, assigned_did = ?, outbound_cid = ?, role = ?,
		    location_id = ?, auth_id = ?, caller_id = ?, voicemail_box_id = ?,
		    forwarding_json = ?, schedule_json = ?, blf_keys_json = ?, voicemail_enabled = ?, record_calls_mode = ?, record_calls = ?
		WHERE id = ?`,
		ext.FirstName, ext.LastName, ext.Email, ext.MobileNumber, ext.AssignedDID, ext.OutboundCID, ext.Role,
		ext.LocationID, ext.AuthID, ext.CallerID, ext.VoicemailBoxID,
		ext.ForwardingJSON, ext.ScheduleJSON, blfJSON, vmEnabled, ext.RecordCallsMode, rec, ext.ID)
	if err == nil && ext.VoicemailBoxID == nil {
		s.ensurePersonalVoicemailBox(ext.ID, ext.Number, ext.CallerID, ext.Email)
	}
	return err
}

// SIPAuthID returns the SIP digest username phones must use. There is deliberately no fallback to
// the extension number: an empty AuthID means nothing can authenticate or be provisioned.
func (e Extension) SIPAuthID() string {
	return strings.TrimSpace(e.AuthID)
}

// validateAuthID checks a SIP auth ID (empty is allowed and means "use the extension number").
// It must be 3-64 chars of letters, digits, '.', '_' or '-', and must not collide with
// another extension's number or auth ID. selfID is the extension being edited (0 when creating);
// selfNumber is its number, which is always allowed.
func (s *Store) validateAuthID(authID string, selfID int64, selfNumber string) error {
	authID = strings.TrimSpace(authID)
	if authID == "" {
		return nil
	}
	if authID == selfNumber {
		return fmt.Errorf("SIP auth ID must differ from the extension number")
	}
	if len(authID) < 3 || len(authID) > 64 {
		return fmt.Errorf("SIP auth ID must be 3-64 characters")
	}
	for _, r := range authID {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-'
		if !ok {
			return fmt.Errorf("SIP auth ID may only contain letters, digits, '.', '_' and '-'")
		}
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM extensions WHERE id != ? AND (number = ? OR auth_id = ?)`, selfID, authID, authID).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("SIP auth ID %q is already in use by another extension", authID)
	}
	return nil
}

// DeleteExtension deletes an extension by ID.
func (s *Store) DeleteExtension(id int64) error {
	_, err := s.db.Exec(`DELETE FROM extensions WHERE id = ?`, id)
	return err
}

// ListLocations returns all configured locations.
func (s *Store) ListLocations() ([]Location, error) {
	rows, err := s.db.Query(`SELECT id, name, site_code, timezone, default_caller_id, emergency_cid, receptionist_type, receptionist_id, assigned_dids, schedule_json, holidays_json, routing_json FROM locations ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Location
	for rows.Next() {
		var l Location
		if err := rows.Scan(&l.ID, &l.Name, &l.SiteCode, &l.Timezone, &l.DefaultCallerID, &l.EmergencyCID, &l.ReceptionistType, &l.ReceptionistID, &l.AssignedDIDs, &l.ScheduleJSON, &l.HolidaysJSON, &l.RoutingJSON); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// NextAvailableSiteCode finds the lowest unused positive integer site code,
// formatted as 2 digits ("01".."99") and auto-expanding to 3+ digits ("100"+).
func (s *Store) NextAvailableSiteCode() (string, error) {
	rows, err := s.db.Query(`SELECT site_code FROM locations`)
	if err != nil {
		return "01", err
	}
	defer rows.Close()
	used := make(map[int]bool)
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err == nil {
			if n, convErr := strconv.Atoi(strings.TrimSpace(code)); convErr == nil && n > 0 {
				used[n] = true
			}
		}
	}
	for n := 1; ; n++ {
		if !used[n] {
			if n < 100 {
				return fmt.Sprintf("%02d", n), nil
			}
			return fmt.Sprintf("%d", n), nil
		}
	}
}

func (s *Store) validateUniqueSiteCode(excludeID int64, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return "", fmt.Errorf("site code %q must be a positive integer", raw)
	}
	rows, qErr := s.db.Query(`SELECT id, site_code FROM locations WHERE id != ?`, excludeID)
	if qErr != nil {
		return "", qErr
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var sc string
		if rows.Scan(&id, &sc) == nil {
			if existing, cErr := strconv.Atoi(strings.TrimSpace(sc)); cErr == nil && existing == n {
				return "", fmt.Errorf("site code %d is already in use by another location", n)
			}
		}
	}
	return strconv.Itoa(n), nil
}

// CreateLocation inserts a new location, auto-assigning the lowest available site_code if blank.
func (s *Store) CreateLocation(l Location) (int64, error) {
	if l.Timezone == "" {
		l.Timezone = "America/Chicago"
	}
	if strings.TrimSpace(l.SiteCode) == "" {
		code, err := s.NextAvailableSiteCode()
		if err != nil {
			return 0, err
		}
		l.SiteCode = code
	} else {
		code, err := s.validateUniqueSiteCode(0, l.SiteCode)
		if err != nil {
			return 0, err
		}
		l.SiteCode = code
	}
	res, err := s.db.Exec(`INSERT INTO locations (name, site_code, timezone, default_caller_id, emergency_cid, receptionist_type, receptionist_id, assigned_dids, schedule_json, holidays_json, routing_json) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		l.Name, l.SiteCode, l.Timezone, l.DefaultCallerID, l.EmergencyCID, l.ReceptionistType, l.ReceptionistID, l.AssignedDIDs, l.ScheduleJSON, l.HolidaysJSON, l.RoutingJSON)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateLocation updates an existing location's settings.
func (s *Store) UpdateLocation(l Location) error {
	if l.Timezone == "" {
		l.Timezone = "America/Chicago"
	}
	code, err := s.validateUniqueSiteCode(l.ID, l.SiteCode)
	if err != nil {
		return err
	}
	l.SiteCode = code
	_, err = s.db.Exec(`UPDATE locations SET name = ?, site_code = ?, timezone = ?, default_caller_id = ?, emergency_cid = ?, receptionist_type = ?, receptionist_id = ?, assigned_dids = ?, schedule_json = ?, holidays_json = ?, routing_json = ? WHERE id = ?`,
		l.Name, l.SiteCode, l.Timezone, l.DefaultCallerID, l.EmergencyCID, l.ReceptionistType, l.ReceptionistID, l.AssignedDIDs, l.ScheduleJSON, l.HolidaysJSON, l.RoutingJSON, l.ID)
	return err
}

// UpdateVoicemailBox updates a standalone voicemail box.
func (s *Store) UpdateVoicemailBox(v VoicemailBox) error {
	if v.EmailMode == "" {
		v.EmailMode = "attach_delete"
	}
	if v.GreetingMode == "" {
		v.GreetingMode = "tts"
	}
	_, err := s.db.Exec(`UPDATE voicemail_boxes SET name = ?, pin = ?, email_to = ?, email_mode = ?, greeting_mode = ?, greeting_prompt_id = ?, tts_text = ? WHERE id = ?`,
		v.Name, v.PIN, v.EmailTo, v.EmailMode, v.GreetingMode, v.GreetingPromptID, v.TTSText, v.ID)
	return err
}

// ListVoicemailBoxes returns all standalone voicemail boxes.
func (s *Store) ListVoicemailBoxes() ([]VoicemailBox, error) {
	rows, err := s.db.Query(`SELECT id, name, pin, email_to, email_mode, greeting_path, greeting_mode, greeting_prompt_id, tts_text, created_at FROM voicemail_boxes ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VoicemailBox
	for rows.Next() {
		var v VoicemailBox
		if err := rows.Scan(&v.ID, &v.Name, &v.PIN, &v.EmailTo, &v.EmailMode, &v.GreetingPath, &v.GreetingMode, &v.GreetingPromptID, &v.TTSText, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// CreateVoicemailBox creates a standalone voicemail box.
func (s *Store) CreateVoicemailBox(v VoicemailBox) (int64, error) {
	if v.PIN == "" {
		v.PIN = random6DigitPIN()
	}
	if v.EmailMode == "" {
		v.EmailMode = "attach_delete"
	}
	if v.GreetingMode == "" {
		v.GreetingMode = "tts"
	}
	res, err := s.db.Exec(`INSERT INTO voicemail_boxes (name, pin, email_to, email_mode, greeting_path, greeting_mode, greeting_prompt_id, tts_text) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		v.Name, v.PIN, v.EmailTo, v.EmailMode, v.GreetingPath, v.GreetingMode, v.GreetingPromptID, v.TTSText)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListTrunks returns all SIP trunks.
func (s *Store) ListTrunks() ([]Trunk, error) {
	rows, err := s.db.Query(`
		SELECT id, name, host, port, transport, username, password, from_domain, default_cid, origination_cidrs, codecs, is_sbc_gateway, secure_rtp, default_dest_type, default_dest_id, enabled, created_at
		FROM trunks ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Trunk
	for rows.Next() {
		var t Trunk
		var sbcInt, srtpInt, enabledInt int
		if err := rows.Scan(&t.ID, &t.Name, &t.Host, &t.Port, &t.Transport, &t.Username, &t.Password, &t.FromDomain, &t.DefaultCID, &t.OriginationCIDRs, &t.Codecs, &sbcInt, &srtpInt, &t.DefaultDestType, &t.DefaultDestID, &enabledInt, &t.CreatedAt); err != nil {
			return nil, err
		}
		t.IsSBCGateway = sbcInt == 1
		t.SecureRTP = srtpInt == 1
		t.Enabled = enabledInt == 1
		out = append(out, t)
	}
	return out, rows.Err()
}

// CreateTrunk inserts a SIP trunk.
func (s *Store) CreateTrunk(t Trunk) (int64, error) {
	if t.Port <= 0 {
		t.Port = 5060
	}
	if t.Transport == "" {
		t.Transport = "udp"
	}
	if t.Codecs == "" {
		t.Codecs = "PCMU,PCMA"
	}
	sbc := 0
	if t.IsSBCGateway {
		sbc = 1
	}
	srtp := 0
	if t.SecureRTP {
		srtp = 1
	}
	enabled := 0
	if t.Enabled {
		enabled = 1
	}
	res, err := s.db.Exec(`
		INSERT INTO trunks (name, host, port, transport, username, password, from_domain, default_cid, origination_cidrs, codecs, is_sbc_gateway, secure_rtp, default_dest_type, default_dest_id, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.Name, t.Host, t.Port, t.Transport, t.Username, t.Password, t.FromDomain, t.DefaultCID, t.OriginationCIDRs, t.Codecs, sbc, srtp, t.DefaultDestType, t.DefaultDestID, enabled)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateTrunk updates an existing SIP trunk.
func (s *Store) UpdateTrunk(t Trunk) error {
	if t.Port <= 0 {
		t.Port = 5060
	}
	if t.Transport == "" {
		t.Transport = "udp"
	}
	if t.Codecs == "" {
		t.Codecs = "PCMU,PCMA"
	}
	sbc := 0
	if t.IsSBCGateway {
		sbc = 1
	}
	srtp := 0
	if t.SecureRTP {
		srtp = 1
	}
	_, err := s.db.Exec(`
		UPDATE trunks SET name = ?, host = ?, port = ?, transport = ?, username = ?,
		password = CASE WHEN ? != '' THEN ? ELSE password END,
		from_domain = ?, default_cid = ?, origination_cidrs = ?, codecs = ?, is_sbc_gateway = ?, secure_rtp = ?, default_dest_type = ?, default_dest_id = ?
		WHERE id = ?`,
		t.Name, t.Host, t.Port, t.Transport, t.Username,
		t.Password, t.Password,
		t.FromDomain, t.DefaultCID, t.OriginationCIDRs, t.Codecs, sbc, srtp, t.DefaultDestType, t.DefaultDestID, t.ID)
	return err
}

// DeleteTrunk deletes a SIP trunk by ID.
func (s *Store) DeleteTrunk(id int64) error {
	_, err := s.db.Exec(`DELETE FROM trunks WHERE id = ?`, id)
	return err
}

// ListInboundRoutes returns enabled or all inbound DID routes ordered by priority.
func (s *Store) ListInboundRoutes() ([]InboundRoute, error) {
	rows, err := s.db.Query(`SELECT id, name, did_pattern, trunk_id, location_id, destination_type, destination_id, priority, enabled FROM inbound_routes ORDER BY priority ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InboundRoute
	for rows.Next() {
		var r InboundRoute
		var enabledInt int
		if err := rows.Scan(&r.ID, &r.Name, &r.DIDPattern, &r.TrunkID, &r.LocationID, &r.DestinationType, &r.DestinationID, &r.Priority, &enabledInt); err != nil {
			return nil, err
		}
		r.Enabled = enabledInt == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateInboundRoute inserts an inbound DID route.
func (s *Store) CreateInboundRoute(r InboundRoute) (int64, error) {
	enabled := 0
	if r.Enabled {
		enabled = 1
	}
	res, err := s.db.Exec(`INSERT INTO inbound_routes (name, did_pattern, trunk_id, location_id, destination_type, destination_id, priority, enabled) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Name, r.DIDPattern, r.TrunkID, r.LocationID, r.DestinationType, r.DestinationID, r.Priority, enabled)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListOutboundRoutes returns outbound dialing rules ordered by priority.
func (s *Store) ListOutboundRoutes() ([]OutboundRoute, error) {
	rows, err := s.db.Query(`SELECT id, name, pattern, from_extensions, number_length, trunk_id, failover_trunk_id, strip_digits, prepend, priority, enabled FROM outbound_routes ORDER BY priority ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboundRoute
	for rows.Next() {
		var r OutboundRoute
		var enabledInt int
		if err := rows.Scan(&r.ID, &r.Name, &r.Pattern, &r.FromExtensions, &r.NumberLength, &r.TrunkID, &r.FailoverTrunkID, &r.StripDigits, &r.Prepend, &r.Priority, &enabledInt); err != nil {
			return nil, err
		}
		r.Enabled = enabledInt == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateOutboundRoute inserts an outbound dialing rule.
func (s *Store) CreateOutboundRoute(r OutboundRoute) (int64, error) {
	enabled := 0
	if r.Enabled {
		enabled = 1
	}
	res, err := s.db.Exec(`INSERT INTO outbound_routes (name, pattern, from_extensions, number_length, trunk_id, failover_trunk_id, strip_digits, prepend, priority, enabled) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Name, r.Pattern, r.FromExtensions, r.NumberLength, r.TrunkID, r.FailoverTrunkID, r.StripDigits, r.Prepend, r.Priority, enabled)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateOutboundRoute updates an existing outbound dialing rule.
func (s *Store) UpdateOutboundRoute(r OutboundRoute) error {
	enabled := 0
	if r.Enabled {
		enabled = 1
	}
	_, err := s.db.Exec(`UPDATE outbound_routes SET name = ?, pattern = ?, from_extensions = ?, number_length = ?, trunk_id = ?, failover_trunk_id = ?, strip_digits = ?, prepend = ?, priority = ?, enabled = ? WHERE id = ?`,
		r.Name, r.Pattern, r.FromExtensions, r.NumberLength, r.TrunkID, r.FailoverTrunkID, r.StripDigits, r.Prepend, r.Priority, enabled, r.ID)
	return err
}

// DeleteOutboundRoute deletes an outbound dialing rule by ID.
func (s *Store) DeleteOutboundRoute(id int64) error {
	_, err := s.db.Exec(`DELETE FROM outbound_routes WHERE id = ?`, id)
	return err
}

// UpdateExtensionPresence updates a user's presence status and forwarding targets.
func (s *Store) UpdateExtensionPresence(number, status, fwdNoAns, fwdBusy string) error {
	if status == "" {
		status = "available"
	}
	_, err := s.db.Exec(`UPDATE extensions SET presence_status = ?, forward_no_answer = ?, forward_busy = ? WHERE number = ?`,
		status, fwdNoAns, fwdBusy, number)
	return err
}

// InsertCDR records a call detail record.
func (s *Store) InsertCDR(c CDR) error {
	if c.StartedAt.IsZero() {
		c.StartedAt = time.Now().UTC()
	}
	_, err := s.db.Exec(`
		INSERT INTO cdrs (call_id, direction, from_number, to_number, did_called, route_path, ivr_option, answered_by, hangup_by, trunk_name, started_at, answered_at, ended_at, duration_sec, disposition)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.CallID, c.Direction, c.FromNumber, c.ToNumber, c.DIDCalled, c.RoutePath, c.IVROption, c.AnsweredBy, c.HangupBy, c.TrunkName, c.StartedAt, c.AnsweredAt, c.EndedAt, c.DurationSec, c.Disposition)
	return err
}

// ListRecentCDRs returns the most recent CDRs up to limit.
func (s *Store) ListRecentCDRs(limit int) ([]CDR, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`
		SELECT id, call_id, direction, from_number, to_number, did_called, route_path, ivr_option, answered_by, hangup_by,
		       trunk_name, started_at, answered_at, ended_at, duration_sec, disposition,
		       COALESCE((SELECT id FROM call_recordings cr WHERE cr.call_id = cdrs.call_id ORDER BY cr.id DESC LIMIT 1), 0)
		FROM cdrs ORDER BY started_at DESC LIMIT ?`, limit)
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

// ListCountryRules returns all dialing country rules.
func (s *Store) ListCountryRules() ([]CountryRuleRecord, error) {
	rows, err := s.db.Query(`SELECT id, country_code, action, description, enabled FROM country_rules ORDER BY length(country_code) DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CountryRuleRecord
	for rows.Next() {
		var r CountryRuleRecord
		var en int
		if err := rows.Scan(&r.ID, &r.CountryCode, &r.Action, &r.Description, &en); err != nil {
			return nil, err
		}
		r.Enabled = en == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateCountryRule inserts a country allow/block rule.
func (s *Store) CreateCountryRule(r CountryRuleRecord) (int64, error) {
	en := 0
	if r.Enabled {
		en = 1
	}
	res, err := s.db.Exec(`INSERT INTO country_rules (country_code, action, description, enabled) VALUES (?, ?, ?, ?)`,
		r.CountryCode, r.Action, r.Description, en)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// DeleteCountryRule deletes a country rule by ID.
func (s *Store) DeleteCountryRule(id int64) error {
	_, err := s.db.Exec(`DELETE FROM country_rules WHERE id = ?`, id)
	return err
}

// ReplaceAllowedCountryRules replaces all 'allow' country rules with the provided list.
func (s *Store) ReplaceAllowedCountryRules(rules []CountryRuleRecord) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM country_rules WHERE action = 'allow'`); err != nil {
		_ = tx.Rollback()
		return err
	}
	for _, r := range rules {
		code := strings.TrimPrefix(strings.TrimSpace(r.CountryCode), "+")
		if code == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO country_rules (country_code, action, description, enabled) VALUES (?, 'allow', ?, 1)`,
			code, r.Description); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// ListCIDBlacklist returns all blocked inbound caller ID patterns.
func (s *Store) ListCIDBlacklist() ([]CIDBlacklistEntry, error) {
	rows, err := s.db.Query(`SELECT id, pattern, reason, created_at FROM cid_blacklist ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CIDBlacklistEntry
	for rows.Next() {
		var e CIDBlacklistEntry
		if err := rows.Scan(&e.ID, &e.Pattern, &e.Reason, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// CreateCIDBlacklist adds a pattern to the inbound CID blacklist.
func (s *Store) CreateCIDBlacklist(pattern, reason string) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO cid_blacklist (pattern, reason) VALUES (?, ?)`, pattern, reason)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// DeleteCIDBlacklist removes an entry from the CID blacklist.
func (s *Store) DeleteCIDBlacklist(id int64) error {
	_, err := s.db.Exec(`DELETE FROM cid_blacklist WHERE id = ?`, id)
	return err
}

// ListInboundCIDRules returns all inbound CID redirection rules ordered by priority.
func (s *Store) ListInboundCIDRules() ([]InboundCIDRule, error) {
	rows, err := s.db.Query(`
		SELECT id, name, cid_pattern, did_pattern, destination_type, destination_id, priority, enabled
		FROM inbound_cid_rules ORDER BY priority ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InboundCIDRule
	for rows.Next() {
		var r InboundCIDRule
		var en int
		if err := rows.Scan(&r.ID, &r.Name, &r.CIDPattern, &r.DIDPattern, &r.DestinationType, &r.DestinationID, &r.Priority, &en); err != nil {
			return nil, err
		}
		r.Enabled = en == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateInboundCIDRule inserts an inbound CID redirection rule.
func (s *Store) CreateInboundCIDRule(r InboundCIDRule) (int64, error) {
	if r.DestinationType == "" {
		r.DestinationType = "extension"
	}
	en := 0
	if r.Enabled {
		en = 1
	}
	res, err := s.db.Exec(`
		INSERT INTO inbound_cid_rules (name, cid_pattern, did_pattern, destination_type, destination_id, priority, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		r.Name, r.CIDPattern, r.DIDPattern, r.DestinationType, r.DestinationID, r.Priority, en)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// DeleteInboundCIDRule deletes an inbound CID rule by ID.
func (s *Store) DeleteInboundCIDRule(id int64) error {
	_, err := s.db.Exec(`DELETE FROM inbound_cid_rules WHERE id = ?`, id)
	return err
}

// SetExtensionSIPCredentials rotates both the SIP auth ID and password for an extension by ID.
// The auth ID is validated like any other (format and uniqueness).
func (s *Store) SetExtensionSIPCredentials(id int64, authID, secret string) error {
	var number string
	if err := s.db.QueryRow(`SELECT number FROM extensions WHERE id = ?`, id).Scan(&number); err != nil {
		return err
	}
	if err := s.validateAuthID(authID, id, number); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE extensions SET auth_id = ?, sip_secret = ? WHERE id = ?`, authID, secret, id)
	return err
}

const authIDAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

// GenerateSIPAuthID returns a random 10-character SIP digest username.
func GenerateSIPAuthID() (string, error) {
	b := make([]byte, 10)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate SIP auth ID: %w", err)
	}
	for i := range b {
		b[i] = authIDAlphabet[int(b[i])%len(authIDAlphabet)]
	}
	return string(b), nil
}

// newUniqueAuthID generates an auth ID that passes validation for the given extension.
func (s *Store) newUniqueAuthID(selfID int64, selfNumber string) (string, error) {
	for i := 0; i < 10; i++ {
		cand, err := GenerateSIPAuthID()
		if err != nil {
			return "", err
		}
		if s.validateAuthID(cand, selfID, selfNumber) == nil {
			return cand, nil
		}
	}
	return "", fmt.Errorf("could not generate a unique SIP auth ID")
}

// backfillAuthIDs gives every extension without a SIP auth ID a generated one, so phone configs
// and registration never fall back to the extension number.
func (s *Store) backfillAuthIDs() error {
	rows, err := s.db.Query(`SELECT id, number FROM extensions WHERE auth_id = ''`)
	if err != nil {
		return err
	}
	type pending struct {
		id     int64
		number string
	}
	var todo []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.number); err != nil {
			rows.Close()
			return err
		}
		todo = append(todo, p)
	}
	rows.Close()
	for _, p := range todo {
		a, err := s.newUniqueAuthID(p.id, p.number)
		if err != nil {
			return err
		}
		if _, err := s.db.Exec(`UPDATE extensions SET auth_id = ? WHERE id = ?`, a, p.id); err != nil {
			return err
		}
	}
	return nil
}

// separateLegacyWebPasswords fixes legacy accounts that have no web password hash and therefore
// log in to the web UI with their SIP secret. The existing secret becomes the user's bcrypt web
// password (so their login keeps working) and the SIP secret is replaced with a fresh random one,
// so the user's password is never written into a phone provisioning file.
func (s *Store) separateLegacyWebPasswords() error {
	rows, err := s.db.Query(`SELECT id, sip_secret FROM extensions WHERE web_password_hash = '' AND sip_secret != ''`)
	if err != nil {
		return err
	}
	type legacy struct {
		id     int64
		secret string
	}
	var todo []legacy
	for rows.Next() {
		var l legacy
		if err := rows.Scan(&l.id, &l.secret); err != nil {
			rows.Close()
			return err
		}
		todo = append(todo, l)
	}
	rows.Close()
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	for _, l := range todo {
		hash, err := bcrypt.GenerateFromPassword([]byte(l.secret), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		b := make([]byte, 24)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		for i := range b {
			b[i] = alphabet[int(b[i])%len(alphabet)]
		}
		if _, err := s.db.Exec(`UPDATE extensions SET web_password_hash = ?, sip_secret = ? WHERE id = ?`, string(hash), string(b), l.id); err != nil {
			return err
		}
	}
	return nil
}
