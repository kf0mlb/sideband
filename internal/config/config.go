package config

import (
	"encoding/json"
	"os"
	"strconv"
)

// Config holds runtime settings for the Sideband PBX server.
type Config struct {
	HTTPAddr   string `json:"http_addr"`
	SIPUDPAddr string `json:"sip_udp_addr"`
	SIPTCPAddr string `json:"sip_tcp_addr"`
	SIPTLSAddr string `json:"sip_tls_addr"`

	TLSCertFile  string `json:"tls_cert_file"`
	TLSKeyFile   string `json:"tls_key_file"`
	ACMEDomain   string `json:"acme_domain"`
	ACMEEmail    string `json:"acme_email"`
	ACMECacheDir string `json:"acme_cache_dir"`

	// ExternalIP is advertised in SIP Contact/Via and SDP c= when behind NAT.
	// Leave empty to use STUN discovery (if STUNServer is set) or the local interface IP.
	ExternalIP         string   `json:"external_ip"`
	STUNServer         string   `json:"stun_server"`
	SIPRealm           string   `json:"sip_realm"`
	DefaultCountryCode string   `json:"default_country_code"`
	Codecs             []string `json:"codecs"`

	RTPPortMin int `json:"rtp_port_min"`
	RTPPortMax int `json:"rtp_port_max"`

	TURNAddr  string `json:"turn_addr"`
	TURNRealm string `json:"turn_realm"`
	TURNUser  string `json:"turn_user"`
	TURNPass  string `json:"turn_pass"`

	DBPath string `json:"db_path"`

	// AuthRateLimitPerMin caps failed SIP REGISTER/INVITE auth attempts per IP.
	AuthRateLimitPerMin int `json:"auth_rate_limit_per_min"`

	RecordCalls bool   `json:"record_calls"`
	S3Endpoint  string `json:"s3_endpoint"`
	S3Bucket    string `json:"s3_bucket"`
	S3Region    string `json:"s3_region"`
	S3AccessKey string `json:"s3_access_key"`
	S3SecretKey string `json:"s3_secret_key"`
}

// Default returns a Config with sensible defaults for local dev and single-node Docker.
func Default() Config {
	return Config{
		HTTPAddr:            ":8080",
		SIPUDPAddr:          ":5060",
		SIPTCPAddr:          ":5060",
		SIPTLSAddr:          ":5061",
		SIPRealm:            "sideband.local",
		DefaultCountryCode:  "1",
		Codecs:              []string{"PCMU", "PCMA", "G722"},
		RTPPortMin:          10000,
		RTPPortMax:          20000,
		TURNAddr:            ":3478",
		TURNRealm:           "sideband",
		TURNUser:            "sideband",
		TURNPass:            "sideband-turn-dev",
		DBPath:              "sideband.db",
		ACMECacheDir:        "certs",
		AuthRateLimitPerMin: 30,
	}
}

// Load reads config from an optional JSON file path, then applies env overrides.
func Load(path string) (Config, error) {
	cfg := Default()
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			if !os.IsNotExist(err) {
				return cfg, err
			}
		} else if err := json.Unmarshal(data, &cfg); err != nil {
			return cfg, err
		}
	}

	applyEnv(&cfg.HTTPAddr, "SIDEBAND_HTTP_ADDR")
	applyEnv(&cfg.SIPUDPAddr, "SIDEBAND_SIP_UDP_ADDR")
	applyEnv(&cfg.SIPTCPAddr, "SIDEBAND_SIP_TCP_ADDR")
	applyEnv(&cfg.SIPTLSAddr, "SIDEBAND_SIP_TLS_ADDR")
	applyEnv(&cfg.TLSCertFile, "SIDEBAND_TLS_CERT")
	applyEnv(&cfg.TLSKeyFile, "SIDEBAND_TLS_KEY")
	applyEnv(&cfg.ACMEDomain, "SIDEBAND_ACME_DOMAIN")
	applyEnv(&cfg.ACMEEmail, "SIDEBAND_ACME_EMAIL")
	applyEnv(&cfg.ACMECacheDir, "SIDEBAND_ACME_CACHE")
	applyEnv(&cfg.ExternalIP, "SIDEBAND_EXTERNAL_IP")
	applyEnv(&cfg.STUNServer, "SIDEBAND_STUN_SERVER")
	applyEnv(&cfg.SIPRealm, "SIDEBAND_SIP_REALM")
	applyEnv(&cfg.DefaultCountryCode, "SIDEBAND_DEFAULT_CC")
	applyEnv(&cfg.TURNAddr, "SIDEBAND_TURN_ADDR")
	applyEnv(&cfg.TURNUser, "SIDEBAND_TURN_USER")
	applyEnv(&cfg.TURNPass, "SIDEBAND_TURN_PASS")
	applyEnv(&cfg.DBPath, "SIDEBAND_DB_PATH")
	applyEnv(&cfg.S3Endpoint, "SIDEBAND_S3_ENDPOINT")
	applyEnv(&cfg.S3Bucket, "SIDEBAND_S3_BUCKET")
	applyEnv(&cfg.S3Region, "SIDEBAND_S3_REGION")
	applyEnv(&cfg.S3AccessKey, "SIDEBAND_S3_ACCESS_KEY")
	applyEnv(&cfg.S3SecretKey, "SIDEBAND_S3_SECRET_KEY")
	applyEnvInt(&cfg.RTPPortMin, "SIDEBAND_RTP_PORT_MIN")
	applyEnvInt(&cfg.RTPPortMax, "SIDEBAND_RTP_PORT_MAX")
	applyEnvInt(&cfg.AuthRateLimitPerMin, "SIDEBAND_AUTH_RATE_LIMIT")

	return cfg, nil
}

func applyEnv(dst *string, key string) {
	if v := os.Getenv(key); v != "" {
		*dst = v
	}
}

func applyEnvInt(dst *int, key string) {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			*dst = n
		}
	}
}
