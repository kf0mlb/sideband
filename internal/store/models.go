package store

import "time"

// LocationHoliday represents a date or recurring rule when a location is closed all day.
type LocationHoliday struct {
	Type    string `json:"type,omitempty"`    // once, yearly_date, yearly_nth
	Date    string `json:"date,omitempty"`    // YYYY-MM-DD (for once)
	Month   int    `json:"month,omitempty"`   // 1..12
	Day     int    `json:"day,omitempty"`     // 1..31
	Nth     int    `json:"nth,omitempty"`     // 1..4 or -1 (last)
	Weekday int    `json:"weekday,omitempty"` // 0=Sun..6=Sat
	Name    string `json:"name"`
}

// LocationDestConfig configures the call routing destination and optional announcement for a location state.
type LocationDestConfig struct {
	DestType         string `json:"dest_type"` // "", hangup, extension, voicemail, ring_group, ivr, queue, external
	DestID           string `json:"dest_id"`
	PlayAnnouncement bool   `json:"play_announcement"`
	PromptID         *int64 `json:"prompt_id,omitempty"`
	TTSText          string `json:"tts_text,omitempty"`
}

// LocationRoutingConfig holds open/closed/break/holiday destinations for a location.
type LocationRoutingConfig struct {
	Open    LocationDestConfig `json:"open"`
	Closed  LocationDestConfig `json:"closed"`
	Break   LocationDestConfig `json:"break"`
	Holiday LocationDestConfig `json:"holiday"`
}

// Location represents a physical site or branch with its own caller ID, site code, timezone, schedule, and DID routing.
type Location struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	SiteCode         string `json:"site_code"`
	Timezone         string `json:"timezone"`
	DefaultCallerID  string `json:"default_caller_id"`
	EmergencyCID     string `json:"emergency_cid"`
	ReceptionistType string `json:"receptionist_type"` // "", extension, ring_group, queue
	ReceptionistID   string `json:"receptionist_id"`
	AssignedDIDs     string `json:"assigned_dids"`
	ScheduleJSON     string `json:"schedule_json"`
	HolidaysJSON     string `json:"holidays_json"`
	RoutingJSON      string `json:"routing_json"`
}

// VoicemailBox is a standalone mailbox decoupled from user extensions so it can
// attach to any user, ring group, call queue, or IVR without burning extensions.
type VoicemailBox struct {
	ID               int64     `json:"id"`
	Name             string    `json:"name"`
	PIN              string    `json:"pin"`
	EmailTo          string    `json:"email_to"`
	EmailMode        string    `json:"email_mode"` // none, notify_only, attach_keep, attach_delete
	GreetingPath     string    `json:"greeting_path"`
	GreetingMode     string    `json:"greeting_mode"` // tts, prompt
	GreetingPromptID *int64    `json:"greeting_prompt_id"`
	TTSText          string    `json:"tts_text"`
	CreatedAt        time.Time `json:"created_at"`
}

// User represents a person in the organization.
type User struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

// Extension is a dialable internal endpoint that supports multiple simultaneous
// device registrations (e.g., Yealink desk phone + WebRTC browser + mobile).
type Extension struct {
	ID               int64     `json:"id"`
	Number           string    `json:"number"`
	FirstName        string    `json:"first_name"`
	LastName         string    `json:"last_name"`
	Email            string    `json:"email"`
	MobileNumber     string    `json:"mobile_number"`
	AssignedDID      string    `json:"assigned_did"`
	OutboundCID      string    `json:"outbound_cid"`
	Role             string    `json:"role"` // system_owner, system_admin, location_admin, supervisor, receptionist, user
	UserID           *int64    `json:"user_id"`
	LocationID       *int64    `json:"location_id"`
	SIPSecret        string    `json:"-"`
	AuthID           string    `json:"auth_id"` // SIP digest username; empty means "use Number"
	WebPasswordHash  string    `json:"-"`
	TOTPSecret       string    `json:"-"`
	TOTPEnabled      bool      `json:"totp_enabled"`
	CallerID         string    `json:"caller_id"`
	MaxContacts      int       `json:"max_contacts"`
	VoicemailBoxID   *int64    `json:"voicemail_box_id"`
	PresenceStatus   string    `json:"presence_status"` // available, away, dnd
	ForwardNoAnswer  string    `json:"forward_no_answer"`
	ForwardBusy      string    `json:"forward_busy"`
	ForwardingJSON   string    `json:"forwarding_json"`
	ScheduleJSON     string    `json:"schedule_json"`
	BLFKeysJSON      string    `json:"blf_keys_json"`
	VoicemailEnabled bool      `json:"voicemail_enabled"`
	RecordCallsMode  string    `json:"record_calls_mode"` // off, all, external
	RecordCalls      bool      `json:"record_calls"`
	Enabled          bool      `json:"enabled"`
	CreatedAt        time.Time `json:"created_at"`

	// Joined display fields
	UserName     string `json:"user_name,omitempty"`
	LocationName string `json:"location_name,omitempty"`
}

// ExtensionStatusRule defines forwarding and call-handling options for an extension status.
type ExtensionStatusRule struct {
	NoAnswerTimeout   int    `json:"no_answer_timeout,omitempty"`
	NoAnswerExtDest   string `json:"no_answer_ext_dest,omitempty"` // voicemail, extension, mobile, external, busy
	NoAnswerExtTarget string `json:"no_answer_ext_target,omitempty"`
	NoAnswerIntDest   string `json:"no_answer_int_dest,omitempty"` // same, voicemail, extension, mobile, external, busy
	NoAnswerIntTarget string `json:"no_answer_int_target,omitempty"`
	BusyExtDest       string `json:"busy_ext_dest,omitempty"`
	BusyExtTarget     string `json:"busy_ext_target,omitempty"`
	BusyIntDest       string `json:"busy_int_dest,omitempty"`
	BusyIntTarget     string `json:"busy_int_target,omitempty"`
	ExtDest           string `json:"ext_dest,omitempty"` // for away / dnd
	ExtTarget         string `json:"ext_target,omitempty"`
	IntDest           string `json:"int_dest,omitempty"`
	IntTarget         string `json:"int_target,omitempty"`
	RingMobile        bool   `json:"ring_mobile,omitempty"`
	LogoutQueues      bool   `json:"logout_queues,omitempty"`
	AcceptRingGroups  bool   `json:"accept_ring_groups"`
}

// CallExceptionRule routes calls matching CallerPattern and time window to a specific destination.
type CallExceptionRule struct {
	CallerPattern string `json:"caller_pattern"`
	During        string `json:"during"` // all_day, office_hours, out_of_office, specific_hours
	StartTime     string `json:"start_time,omitempty"`
	EndTime       string `json:"end_time,omitempty"`
	DestType      string `json:"dest_type"` // voicemail, extension, mobile, external, busy
	DestTarget    string `json:"dest_target,omitempty"`
}

// ExtensionForwardingConfig holds per-status call handling rules and caller exceptions.
type ExtensionForwardingConfig struct {
	Available  ExtensionStatusRule `json:"available"`
	Away       ExtensionStatusRule `json:"away"`
	DND        ExtensionStatusRule `json:"dnd"`
	Exceptions []CallExceptionRule `json:"exceptions"`
}

// DaySchedule represents open/close and break hours for a single weekday.
type DaySchedule struct {
	Enabled    bool   `json:"enabled"`
	Open       string `json:"open"`
	Close      string `json:"close"`
	BreakOpen  string `json:"break_open,omitempty"`
	BreakClose string `json:"break_close,omitempty"`
}

// ExtensionScheduleConfig holds office-hours schedule overrides for an extension.
type ExtensionScheduleConfig struct {
	Mode string                 `json:"mode"` // location, specific
	Days map[string]DaySchedule `json:"days,omitempty"`
}

// Trunk represents an external SIP trunk (e.g., Twilio Elastic SIP Trunking or Yealink SBC).
type Trunk struct {
	ID               int64     `json:"id"`
	Name             string    `json:"name"`
	Host             string    `json:"host"`
	Port             int       `json:"port"`
	Transport        string    `json:"transport"` // udp, tcp, tls
	Username         string    `json:"username"`
	Password         string    `json:"-"`
	FromDomain       string    `json:"from_domain"`
	DefaultCID       string    `json:"default_cid"`
	OriginationCIDRs string    `json:"origination_cidrs"` // comma-separated IPs/CIDRs allowed for inbound trunk calls
	Codecs           string    `json:"codecs"`            // comma-separated, e.g. "PCMU,PCMA,G722"
	IsSBCGateway     bool      `json:"is_sbc_gateway"`
	SecureRTP        bool      `json:"secure_rtp"`        // SDES-SRTP (RTP/SAVP) for Twilio Secure Trunking
	DefaultDestType  string    `json:"default_dest_type"` // extension, ring_group, ivr, queue
	DefaultDestID    string    `json:"default_dest_id"`
	Enabled          bool      `json:"enabled"`
	CreatedAt        time.Time `json:"created_at"`
}

// CountryRuleRecord persists allowed/blocked dialing country codes.
type CountryRuleRecord struct {
	ID          int64  `json:"id"`
	CountryCode string `json:"country_code"`
	Action      string `json:"action"` // allow, block
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
}

// CIDBlacklistEntry blocks unwanted inbound caller IDs.
type CIDBlacklistEntry struct {
	ID        int64     `json:"id"`
	Pattern   string    `json:"pattern"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

// InboundCIDRule redirects calls from a matching caller ID (and optional DID) directly
// to a specific destination, bypassing normal DID/IVR/queue routing.
type InboundCIDRule struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	CIDPattern      string `json:"cid_pattern"`
	DIDPattern      string `json:"did_pattern"`
	DestinationType string `json:"destination_type"`
	DestinationID   string `json:"destination_id"`
	Priority        int    `json:"priority"`
	Enabled         bool   `json:"enabled"`
}

// Department groups users/extensions with an office-hours schedule and holidays.
type Department struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	LocationID   *int64 `json:"location_id"`
	HoursJSON    string `json:"hours_json"`
	HolidaysJSON string `json:"holidays_json"`
}

// AudioPrompt stores an uploaded WAV prompt or Music-on-Hold track.
type AudioPrompt struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	FilePath string `json:"file_path"`
	Kind     string `json:"kind"` // prompt, moh
}

// RingGroup rings multiple extensions simultaneously or sequentially (hunt).
type RingGroup struct {
	ID             int64  `json:"id"`
	Number         string `json:"number"`
	Name           string `json:"name"`
	Strategy       string `json:"strategy"` // simultaneous, hunt
	Members        string `json:"members"`  // comma-separated extension numbers
	RingTimeoutSec int    `json:"ring_timeout_sec"`
	OverflowType   string `json:"overflow_type"` // voicemail, extension, hangup
	OverflowID     string `json:"overflow_id"`
	PromptID       *int64 `json:"prompt_id"`
	TTSText        string `json:"tts_text"`
}

// IVROption maps a DTMF key ("1", "2", "*", etc.) to a destination.
type IVROption struct {
	DestType string `json:"dest_type"`
	DestID   string `json:"dest_id"`
}

// IVR represents a Digital Receptionist menu.
type IVR struct {
	ID              int64  `json:"id"`
	Number          string `json:"number"`
	Name            string `json:"name"`
	PromptID        *int64 `json:"prompt_id"`
	TTSText         string `json:"tts_text"`
	TimeoutSec      int    `json:"timeout_sec"`
	OptionsJSON     string `json:"options_json"`
	TimeoutDestType string `json:"timeout_dest_type"`
	TimeoutDestID   string `json:"timeout_dest_id"`
}

// CallQueue holds callers on MOH and distributes them to agents.
type CallQueue struct {
	ID           int64  `json:"id"`
	Number       string `json:"number"`
	Name         string `json:"name"`
	Strategy     string `json:"strategy"` // ring_all, round_robin
	MOHPromptID  *int64 `json:"moh_prompt_id"`
	Agents       string `json:"agents"` // comma-separated extension numbers
	MaxWaitSec   int    `json:"max_wait_sec"`
	OverflowType string `json:"overflow_type"`
	OverflowID   string `json:"overflow_id"`
	TTSText      string `json:"tts_text"`
	RecordCalls  bool   `json:"record_calls"`
}

// VoicemailMessage stores a recorded message in a standalone VoicemailBox.
type VoicemailMessage struct {
	ID          int64     `json:"id"`
	BoxID       int64     `json:"box_id"`
	FromNumber  string    `json:"from_number"`
	FilePath    string    `json:"file_path"`
	S3Key       string    `json:"s3_key"`
	S3URL       string    `json:"s3_url"`
	Transcript  string    `json:"transcript"`
	DurationSec int       `json:"duration_sec"`
	Heard       bool      `json:"heard"`
	CreatedAt   time.Time `json:"created_at"`
}

// ConferenceRoom represents a named, PIN-protected dial-in conference room
// whose PIN auto-rotates weekly.
type ConferenceRoom struct {
	ID           int64     `json:"id"`
	Number       string    `json:"number"`
	Name         string    `json:"name"`
	CurrentPIN   string    `json:"current_pin"`
	PINRotatedAt time.Time `json:"pin_rotated_at"`
	Enabled      bool      `json:"enabled"`
}

// BLFKeyConfig defines a DSS/BLF key on a provisioned hardware phone.
type BLFKeyConfig struct {
	Key   int    `json:"key"`
	Type  string `json:"type"`  // blf, speeddial, park
	Value string `json:"value"` // extension or orbit (e.g. 701)
	Label string `json:"label"`
}

// PhoneTemplate stores a Go text/template for vendor/model auto-provisioning.
type PhoneTemplate struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Vendor     string `json:"vendor"` // yealink, etc.
	Model      string `json:"model"`  // T54W, T46U, etc.
	ConfigBody string `json:"config_body"`
}

// ProvisionedPhone maps a hardware phone MAC address to an extension and template.
type ProvisionedPhone struct {
	ID          int64     `json:"id"`
	MAC         string    `json:"mac"`
	Vendor      string    `json:"vendor"`
	Model       string    `json:"model"`
	ExtensionID int64     `json:"extension_id"`
	TemplateID  int64     `json:"template_id"`
	BLFKeysJSON string    `json:"blf_keys_json"`
	CreatedAt   time.Time `json:"created_at"`

	ExtNumber    string `json:"ext_number,omitempty"`
	TemplateName string `json:"template_name,omitempty"`
}

// EmailTemplate stores customizable notification templates.
type EmailTemplate struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	EventType string `json:"event_type"` // voicemail, missed_call, system_alert
	Subject   string `json:"subject"`
	Body      string `json:"body"`
}

// PhoneBookEntry stores a company-wide or user-personal contact.
type PhoneBookEntry struct {
	ID           int64  `json:"id"`
	OwnerExt     string `json:"owner_ext"` // blank = company-wide, else extension number
	FirstName    string `json:"first_name"`
	LastName     string `json:"last_name"`
	Company      string `json:"company"`
	Title        string `json:"title"`
	Department   string `json:"department"`
	PhoneNumber  string `json:"phone_number"`
	MobileNumber string `json:"mobile_number"`
	FaxNumber    string `json:"fax_number"`
	Extension    string `json:"extension"`
	Email        string `json:"email"`
	LocationID   *int64 `json:"location_id"`
}

// AuditLog records administrative configuration changes.
type AuditLog struct {
	ID        int64     `json:"id"`
	Actor     string    `json:"actor"`
	Action    string    `json:"action"`
	Target    string    `json:"target"`
	Details   string    `json:"details"`
	CreatedAt time.Time `json:"created_at"`
}

// EventLog records system and telephony events (alerts, blocks, backups).
type EventLog struct {
	ID        int64     `json:"id"`
	Level     string    `json:"level"` // info, warn, error
	Category  string    `json:"category"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"created_at"`
}

// CallRecording tracks a recorded call WAV file and its optional S3 object key.
type CallRecording struct {
	ID          int64     `json:"id"`
	CallID      string    `json:"call_id"`
	FromNumber  string    `json:"from_number"`
	ToNumber    string    `json:"to_number"`
	FilePath    string    `json:"file_path"`
	S3Key       string    `json:"s3_key"`
	S3URL       string    `json:"s3_url"`
	Transcript  string    `json:"transcript"`
	DurationSec int       `json:"duration_sec"`
	CreatedAt   time.Time `json:"created_at"`
}

// CallStats summarizes CDR reporting metrics.
type CallStats struct {
	TotalCalls     int `json:"total_calls"`
	AnsweredCalls  int `json:"answered_calls"`
	MissedCalls    int `json:"missed_calls"`
	BlockedCalls   int `json:"blocked_calls"`
	InboundCalls   int `json:"inbound_calls"`
	OutboundCalls  int `json:"outbound_calls"`
	InternalCalls  int `json:"internal_calls"`
	TotalDuration  int `json:"total_duration_sec"`
	AvgDurationSec int `json:"avg_duration_sec"`
}

// DID represents an inbound/outbound phone number pinned to a specific SIP trunk and assignable to extensions.
type DID struct {
	ID         int64  `json:"id"`
	Number     string `json:"number"`
	Label      string `json:"label"`
	TrunkID    *int64 `json:"trunk_id"`
	TrunkName  string `json:"trunk_name,omitempty"`
	AssignedTo string `json:"assigned_to,omitempty"`
	TargetType string `json:"target_type"` // "", ring_group, ivr, queue, conference
	TargetID   string `json:"target_id"`
}

// InboundRoute maps an incoming DID pattern to a destination (extension, ring_group, queue, ivr, voicemail).
type InboundRoute struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	DIDPattern      string `json:"did_pattern"`
	TrunkID         *int64 `json:"trunk_id"`
	LocationID      *int64 `json:"location_id"`
	DestinationType string `json:"destination_type"`
	DestinationID   string `json:"destination_id"`
	Priority        int    `json:"priority"`
	Enabled         bool   `json:"enabled"`
}

// OutboundRoute maps dialed number patterns to a SIP trunk with optional scoping & failover.
type OutboundRoute struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	Pattern         string `json:"pattern"`
	FromExtensions  string `json:"from_extensions"` // comma-separated extensions or blank for All
	NumberLength    int    `json:"number_length"`   // 0 = any length, or 7, 10, 11, 12
	TrunkID         int64  `json:"trunk_id"`
	FailoverTrunkID *int64 `json:"failover_trunk_id"`
	StripDigits     int    `json:"strip_digits"`
	Prepend         string `json:"prepend"`
	Priority        int    `json:"priority"`
	Enabled         bool   `json:"enabled"`
}

// CDR records a completed or attempted call.
type CDR struct {
	ID          int64      `json:"id"`
	CallID      string     `json:"call_id"`
	Direction   string     `json:"direction"` // internal, inbound, outbound
	FromNumber  string     `json:"from_number"`
	ToNumber    string     `json:"to_number"`
	DIDCalled   string     `json:"did_called"`
	RoutePath   string     `json:"route_path"`
	IVROption   string     `json:"ivr_option"`
	AnsweredBy  string     `json:"answered_by"`
	HangupBy    string     `json:"hangup_by"`
	TrunkName   string     `json:"trunk_name"`
	StartedAt   time.Time  `json:"started_at"`
	AnsweredAt  *time.Time `json:"answered_at,omitempty"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	DurationSec int        `json:"duration_sec"`
	Disposition string     `json:"disposition"` // answered, missed, busy, failed
	RecordingID int64      `json:"recording_id,omitempty"`
}

// SpeedDial maps a short dialable code (e.g. *301) to a destination number/extension.
type SpeedDial struct {
	ID          int64  `json:"id"`
	Code        string `json:"code"`
	OwnerExt    string `json:"owner_ext"` // blank = system-wide, else personal
	Destination string `json:"destination"`
	Label       string `json:"label"`
}
