package notify

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net/smtp"
	"os"
	"path/filepath"
	"strings"
)

// SMTPConfig holds outbound email settings.
type SMTPConfig struct {
	Host string
	Port int
	User string
	Pass string
	From string
}

// Enabled returns true when an SMTP host and sender are configured.
func (c SMTPConfig) Enabled() bool {
	return c.Host != "" && c.From != ""
}

// SendVoicemailEmail sends a MIME email with an optional WAV file attachment.
func SendVoicemailEmail(cfg SMTPConfig, to, subject, body, wavPath string) error {
	if !cfg.Enabled() || strings.TrimSpace(to) == "" {
		return nil
	}
	port := cfg.Port
	if port <= 0 {
		port = 587
	}

	boundary := "sideband-vm-boundary-9a8b7c"
	var msg bytes.Buffer
	msg.WriteString(fmt.Sprintf("From: %s\r\n", cfg.From))
	msg.WriteString(fmt.Sprintf("To: %s\r\n", to))
	msg.WriteString(fmt.Sprintf("Subject: %s\r\n", subject))
	msg.WriteString("MIME-Version: 1.0\r\n")
	msg.WriteString(fmt.Sprintf("Content-Type: multipart/mixed; boundary=%q\r\n\r\n", boundary))

	msg.WriteString(fmt.Sprintf("--%s\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n", boundary, body))

	if wavPath != "" {
		if wavBytes, err := os.ReadFile(wavPath); err == nil {
			msg.WriteString(fmt.Sprintf("--%s\r\nContent-Type: audio/wav; name=%q\r\nContent-Transfer-Encoding: base64\r\nContent-Disposition: attachment; filename=%q\r\n\r\n",
				boundary, filepath.Base(wavPath), filepath.Base(wavPath)))
			enc := base64.StdEncoding.EncodeToString(wavBytes)
			for i := 0; i < len(enc); i += 76 {
				end := i + 76
				if end > len(enc) {
					end = len(enc)
				}
				msg.WriteString(enc[i:end] + "\r\n")
			}
		}
	}
	msg.WriteString(fmt.Sprintf("--%s--\r\n", boundary))

	var auth smtp.Auth
	if cfg.User != "" {
		auth = smtp.PlainAuth("", cfg.User, cfg.Pass, cfg.Host)
	}
	addr := fmt.Sprintf("%s:%d", cfg.Host, port)
	return smtp.SendMail(addr, auth, cfg.From, []string{to}, msg.Bytes())
}
