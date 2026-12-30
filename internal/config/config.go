package config

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Config holds runtime settings for the Sideband PBX server, persisted in sideband.toml.
type Config struct {
	HTTPAddr   string
	SIPUDPAddr string
	SIPTCPAddr string
	SIPTLSAddr string

	TLSCertFile  string
	TLSKeyFile   string
	ACMEDomain   string
	ACMEEmail    string
	ACMECacheDir string

	ExternalIP         string
	STUNServer         string
	SIPRealm           string
	DefaultCountryCode string
	Codecs             []string

	RTPPortMin int
	RTPPortMax int

	TURNAddr  string
	TURNRealm string
	TURNUser  string
	TURNPass  string

	DBPath              string
	AuthRateLimitPerMin int

	RecordCalls bool
	S3Endpoint  string
	S3Bucket    string
	S3Region    string
	S3AccessKey string
	S3SecretKey string

	SMTPHost string
	SMTPPort int
	SMTPUser string
	SMTPPass string
	SMTPFrom string

	STTURL    string
	STTAPIKey string
	STTModel  string
}

// Default returns a Config with sensible defaults for local dev and production.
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
		SMTPPort:            587,
	}
}

// Load reads sideband.toml (creating it with defaults if missing).
func Load(path string) (Config, error) {
	if path == "" {
		path = "sideband.toml"
	}
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			_ = Save(path, cfg)
			return cfg, nil
		}
		return cfg, err
	}
	parseTOML(string(data), &cfg)
	return cfg, nil
}

// Save atomically writes cfg to a human-readable TOML file.
func Save(path string, cfg Config) error {
	if path == "" {
		path = "sideband.toml"
	}
	codecs := strings.Join(cfg.Codecs, ",")
	content := fmt.Sprintf(`# Sideband PBX Configuration (auto-managed by Sideband; safe to inspect/edit during outages)

[server]
http_addr = %q
db_path = %q

[sip]
udp_addr = %q
tcp_addr = %q
tls_addr = %q
realm = %q
default_country_code = %q
codecs = %q
auth_rate_limit_per_min = %d

[network]
external_ip = %q
stun_server = %q
rtp_port_min = %d
rtp_port_max = %d

[turn]
addr = %q
realm = %q
user = %q
pass = %q

[tls]
cert_file = %q
key_file = %q
acme_domain = %q
acme_email = %q
acme_cache_dir = %q

[storage]
record_calls = %t
s3_endpoint = %q
s3_bucket = %q
s3_region = %q
s3_access_key = %q
s3_secret_key = %q

[smtp]
host = %q
port = %d
user = %q
pass = %q
from = %q

[stt]
url = %q
api_key = %q
model = %q
`,
		cfg.HTTPAddr, cfg.DBPath,
		cfg.SIPUDPAddr, cfg.SIPTCPAddr, cfg.SIPTLSAddr, cfg.SIPRealm, cfg.DefaultCountryCode, codecs, cfg.AuthRateLimitPerMin,
		cfg.ExternalIP, cfg.STUNServer, cfg.RTPPortMin, cfg.RTPPortMax,
		cfg.TURNAddr, cfg.TURNRealm, cfg.TURNUser, cfg.TURNPass,
		cfg.TLSCertFile, cfg.TLSKeyFile, cfg.ACMEDomain, cfg.ACMEEmail, cfg.ACMECacheDir,
		cfg.RecordCalls, cfg.S3Endpoint, cfg.S3Bucket, cfg.S3Region, cfg.S3AccessKey, cfg.S3SecretKey,
		cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPUser, cfg.SMTPPass, cfg.SMTPFrom,
		cfg.STTURL, cfg.STTAPIKey, cfg.STTModel,
	)

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func parseTOML(src string, cfg *Config) {
	section := ""
	scanner := bufio.NewScanner(strings.NewReader(src))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v := strings.TrimSpace(kv[1])
		v = strings.Trim(v, `"`)

		switch section + "." + k {
		case "server.http_addr":
			cfg.HTTPAddr = v
		case "server.db_path":
			cfg.DBPath = v
		case "sip.udp_addr":
			cfg.SIPUDPAddr = v
		case "sip.tcp_addr":
			cfg.SIPTCPAddr = v
		case "sip.tls_addr":
			cfg.SIPTLSAddr = v
		case "sip.realm":
			cfg.SIPRealm = v
		case "sip.default_country_code":
			cfg.DefaultCountryCode = v
		case "sip.codecs":
			var out []string
			for _, p := range strings.Split(v, ",") {
				if t := strings.TrimSpace(p); t != "" {
					out = append(out, t)
				}
			}
			if len(out) > 0 {
				cfg.Codecs = out
			}
		case "sip.auth_rate_limit_per_min":
			if n, err := strconv.Atoi(v); err == nil {
				cfg.AuthRateLimitPerMin = n
			}
		case "network.external_ip":
			cfg.ExternalIP = v
		case "network.stun_server":
			cfg.STUNServer = v
		case "network.rtp_port_min":
			if n, err := strconv.Atoi(v); err == nil {
				cfg.RTPPortMin = n
			}
		case "network.rtp_port_max":
			if n, err := strconv.Atoi(v); err == nil {
				cfg.RTPPortMax = n
			}
		case "turn.addr":
			cfg.TURNAddr = v
		case "turn.realm":
			cfg.TURNRealm = v
		case "turn.user":
			cfg.TURNUser = v
		case "turn.pass":
			cfg.TURNPass = v
		case "tls.cert_file":
			cfg.TLSCertFile = v
		case "tls.key_file":
			cfg.TLSKeyFile = v
		case "tls.acme_domain":
			cfg.ACMEDomain = v
		case "tls.acme_email":
			cfg.ACMEEmail = v
		case "tls.acme_cache_dir":
			cfg.ACMECacheDir = v
		case "storage.record_calls":
			cfg.RecordCalls = v == "true"
		case "storage.s3_endpoint":
			cfg.S3Endpoint = v
		case "storage.s3_bucket":
			cfg.S3Bucket = v
		case "storage.s3_region":
			cfg.S3Region = v
		case "storage.s3_access_key":
			cfg.S3AccessKey = v
		case "storage.s3_secret_key":
			cfg.S3SecretKey = v
		case "smtp.host":
			cfg.SMTPHost = v
		case "smtp.port":
			if n, err := strconv.Atoi(v); err == nil {
				cfg.SMTPPort = n
			}
		case "smtp.user":
			cfg.SMTPUser = v
		case "smtp.pass":
			cfg.SMTPPass = v
		case "smtp.from":
			cfg.SMTPFrom = v
		case "stt.url":
			cfg.STTURL = v
		case "stt.api_key":
			cfg.STTAPIKey = v
		case "stt.model":
			cfg.STTModel = v
		}
	}
}
