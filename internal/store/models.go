package store

import "time"

// Location represents a physical site or branch with its own caller ID and timezone.
type Location struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	Timezone        string `json:"timezone"`
	DefaultCallerID string `json:"default_caller_id"`
	EmergencyCID    string `json:"emergency_cid"`
}

// VoicemailBox is a standalone mailbox decoupled from user extensions so it can
// attach to any user, ring group, call queue, or IVR without burning extensions.
type VoicemailBox struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	PIN          string    `json:"pin"`
	EmailTo      string    `json:"email_to"`
	GreetingPath string    `json:"greeting_path"`
	CreatedAt    time.Time `json:"created_at"`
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
	ID             int64     `json:"id"`
	Number         string    `json:"number"`
	UserID         *int64    `json:"user_id"`
	LocationID     *int64    `json:"location_id"`
	SIPSecret      string    `json:"sip_secret"`
	CallerID       string    `json:"caller_id"`
	MaxContacts    int       `json:"max_contacts"`
	VoicemailBoxID *int64    `json:"voicemail_box_id"`
	Enabled        bool      `json:"enabled"`
	CreatedAt      time.Time `json:"created_at"`

	// Joined display fields
	UserName     string `json:"user_name,omitempty"`
	LocationName string `json:"location_name,omitempty"`
}

// Trunk represents an external SIP trunk (e.g., Twilio Elastic SIP Trunking or Yealink SBC).
type Trunk struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	Host         string    `json:"host"`
	Port         int       `json:"port"`
	Transport    string    `json:"transport"` // udp, tcp, tls
	Username     string    `json:"username"`
	Password     string    `json:"password"`
	FromDomain   string    `json:"from_domain"`
	Codecs       string    `json:"codecs"` // comma-separated, e.g. "PCMU,PCMA,G722"
	IsSBCGateway bool      `json:"is_sbc_gateway"`
	Enabled      bool      `json:"enabled"`
	CreatedAt    time.Time `json:"created_at"`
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

// InboundCIDRule matches an inbound caller ID (and optional DID) to rewrite CID or override routing.
type InboundCIDRule struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	CIDPattern      string `json:"cid_pattern"`
	DIDPattern      string `json:"did_pattern"`
	RewriteName     string `json:"rewrite_name"`
	RewriteNumber   string `json:"rewrite_number"`
	DestinationType string `json:"destination_type"`
	DestinationID   string `json:"destination_id"`
	Priority        int    `json:"priority"`
	Enabled         bool   `json:"enabled"`
}

// InboundRoute maps an incoming DID pattern to a destination (extension, ring_group, queue, ivr, voicemail).
type InboundRoute struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	DIDPattern      string `json:"did_pattern"`
	DestinationType string `json:"destination_type"`
	DestinationID   string `json:"destination_id"`
	Priority        int    `json:"priority"`
	Enabled         bool   `json:"enabled"`
}

// OutboundRoute maps dialed number patterns to a SIP trunk with optional digit manipulation.
type OutboundRoute struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Pattern     string `json:"pattern"`
	TrunkID     int64  `json:"trunk_id"`
	StripDigits int    `json:"strip_digits"`
	Prepend     string `json:"prepend"`
	Priority    int    `json:"priority"`
	Enabled     bool   `json:"enabled"`
}

// CDR records a completed or attempted call.
type CDR struct {
	ID          int64      `json:"id"`
	CallID      string     `json:"call_id"`
	Direction   string     `json:"direction"` // internal, inbound, outbound
	FromNumber  string     `json:"from_number"`
	ToNumber    string     `json:"to_number"`
	TrunkName   string     `json:"trunk_name"`
	StartedAt   time.Time  `json:"started_at"`
	AnsweredAt  *time.Time `json:"answered_at,omitempty"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	DurationSec int        `json:"duration_sec"`
	Disposition string     `json:"disposition"` // answered, missed, busy, failed
}
