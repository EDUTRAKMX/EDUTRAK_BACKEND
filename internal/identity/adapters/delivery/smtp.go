package delivery

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"

	"github.com/edutrak/backend/internal/identity/ports"
)

// SMTPConfig describes the mail relay. TLS is mandatory: either implicit TLS (port 465) or STARTTLS, which
// is required (the connection is refused if the server does not offer it) unless InsecureNoTLS is set,
// which config.Load only permits outside production and only for a local test relay.
type SMTPConfig struct {
	Host, Username, Password string
	Port                     int
	From                     string // "EDUTRAK <no-reply@example.edu.mx>" or a bare address
	ImplicitTLS              bool
	InsecureNoTLS            bool
	Timeout                  time.Duration
}

type SMTPSender struct{ cfg SMTPConfig }

func NewSMTPSender(cfg SMTPConfig) (*SMTPSender, error) {
	if cfg.Host == "" || cfg.Port == 0 {
		return nil, errors.New("smtp: host and port are required")
	}
	if _, err := mail.ParseAddress(cfg.From); err != nil {
		return nil, fmt.Errorf("smtp: invalid from address: %w", err)
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 15 * time.Second
	}
	return &SMTPSender{cfg: cfg}, nil
}

// cleanHeader removes CR/LF so no input can inject headers.
func cleanHeader(s string) string { return strings.NewReplacer("\r", "", "\n", "").Replace(s) }

func (s *SMTPSender) SendCode(ctx context.Context, to, code string, purpose ports.CodePurpose) error {
	rcpt, err := mail.ParseAddress(to)
	if err != nil {
		return errors.New("smtp: invalid recipient")
	}
	from, _ := mail.ParseAddress(s.cfg.From)
	msg := "From: " + cleanHeader(from.String()) + "\r\n" +
		"To: " + cleanHeader(rcpt.Address) + "\r\n" +
		"Subject: =?UTF-8?Q?" + qEncode(subject(purpose)) + "?=\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n" +
		bodyText(purpose, code, 10) + "\r\n"

	addr := net.JoinHostPort(s.cfg.Host, fmt.Sprint(s.cfg.Port))
	d := net.Dialer{Timeout: s.cfg.Timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("smtp dial: %w", err)
	}
	_ = conn.SetDeadline(time.Now().Add(s.cfg.Timeout))
	tlsCfg := &tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}
	if s.cfg.ImplicitTLS {
		conn = tls.Client(conn, tlsCfg)
	}
	c, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp client: %w", err)
	}
	defer c.Close()
	if !s.cfg.ImplicitTLS && !s.cfg.InsecureNoTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("smtp: server does not offer STARTTLS")
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("smtp starttls: %w", err)
		}
	}
	if s.cfg.Username != "" {
		auth := smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)
		if s.cfg.InsecureNoTLS {
			auth = plainAuthAnyTLS{auth}
		}
		if err := c.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}
	if err := c.Mail(from.Address); err != nil {
		return fmt.Errorf("smtp mail: %w", err)
	}
	if err := c.Rcpt(rcpt.Address); err != nil {
		return fmt.Errorf("smtp rcpt: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close: %w", err)
	}
	return c.Quit()
}

// plainAuthAnyTLS lets PLAIN run over a non-TLS test relay (never used in production).
type plainAuthAnyTLS struct{ smtp.Auth }

func (a plainAuthAnyTLS) Start(si *smtp.ServerInfo) (string, []byte, error) {
	si2 := *si
	si2.TLS = true
	return a.Auth.Start(&si2)
}

// qEncode is a minimal RFC 2047 Q-encoding for the (fixed, Spanish) subjects.
func qEncode(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		switch {
		case c == ' ':
			b.WriteByte('_')
		case c > 126 || c < 33 || c == '=' || c == '?' || c == '_':
			fmt.Fprintf(&b, "=%02X", c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}
