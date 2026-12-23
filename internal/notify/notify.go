// Package notify sends plain-text email notifications over SMTP
// (design/15 §12). It knows nothing about upload requests: callers compose a
// Message and hand it to a Dispatcher, which sends it in the background.
package notify

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/jdelic/artifactsd/internal/config"
)

// Message is one plain-text email. To holds bare, validated addresses.
type Message struct {
	To      []string
	Subject string
	Body    string
}

// Sender delivers a Message synchronously.
type Sender interface {
	Send(ctx context.Context, msg *Message) error
}

// Mailer is a Sender that delivers through the configured SMTP server.
type Mailer struct {
	cfg config.SMTP
	// heloName is announced in EHLO and used as the Message-ID domain.
	heloName string
	// rootCAs verifies the server certificate; nil uses the system roots.
	rootCAs *x509.CertPool
	// dialAddr, when set, replaces host:port for the TCP connection (tests).
	dialAddr string
	now      func() time.Time
}

// NewMailer returns a Mailer for cfg, which must be enabled and validated.
// heloName is this server's host name (normally the base URL host).
func NewMailer(cfg config.SMTP, heloName string) *Mailer { //nolint:gocritic // copied once at startup
	if heloName == "" {
		heloName = "localhost"
	}
	return &Mailer{cfg: cfg, heloName: heloName, now: time.Now}
}

// Send delivers msg. The context bounds the whole SMTP conversation.
func (m *Mailer) Send(ctx context.Context, msg *Message) error {
	if len(msg.To) == 0 {
		return errors.New("notify: no recipients")
	}
	data, err := m.render(msg)
	if err != nil {
		return err
	}

	conn, err := m.dial(ctx)
	if err != nil {
		return err
	}
	// Abort the conversation when ctx ends; net/smtp has no context support.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}

	c, err := smtp.NewClient(conn, m.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("notify: smtp greeting: %w", err)
	}
	defer func() { _ = c.Close() }()

	if err := c.Hello(m.heloName); err != nil {
		return fmt.Errorf("notify: smtp EHLO: %w", err)
	}
	if m.cfg.TLS == config.SMTPStartTLS {
		// Required, never opportunistic: a server (or an attacker in the path)
		// that does not offer STARTTLS gets nothing in cleartext.
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("notify: smtp server does not offer STARTTLS (set ARTIFACTSD_SMTP_TLS=tls for port 465)")
		}
		if err := c.StartTLS(m.tlsConfig()); err != nil {
			return fmt.Errorf("notify: smtp STARTTLS: %w", err)
		}
	}
	if m.cfg.Username != "" {
		if err := c.Auth(plainAuth{user: m.cfg.Username, pass: m.cfg.Password}); err != nil {
			return fmt.Errorf("notify: smtp AUTH: %w", err)
		}
	}
	if err := c.Mail(m.cfg.From); err != nil {
		return fmt.Errorf("notify: smtp MAIL FROM: %w", err)
	}
	for _, rcpt := range msg.To {
		if err := c.Rcpt(rcpt); err != nil {
			return fmt.Errorf("notify: smtp RCPT TO %s: %w", rcpt, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("notify: smtp DATA: %w", err)
	}
	if _, err := w.Write(data); err != nil {
		_ = w.Close()
		return fmt.Errorf("notify: smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("notify: smtp end of data: %w", err)
	}
	return c.Quit()
}

// plainAuth is AUTH PLAIN (RFC 4616). Unlike smtp.PlainAuth it sends the
// credentials whatever the transport: with ARTIFACTSD_SMTP_TLS=none the admin
// chose plaintext, and that is what they get.
type plainAuth struct{ user, pass string }

func (a plainAuth) Start(*smtp.ServerInfo) (proto string, toServer []byte, err error) {
	return "PLAIN", []byte("\x00" + a.user + "\x00" + a.pass), nil
}

func (plainAuth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("unexpected server challenge")
	}
	return nil, nil
}

func (m *Mailer) dial(ctx context.Context) (net.Conn, error) {
	addr := net.JoinHostPort(m.cfg.Host, strconv.Itoa(m.cfg.Port))
	if m.dialAddr != "" {
		addr = m.dialAddr
	}
	d := &net.Dialer{Timeout: 30 * time.Second}
	if m.cfg.TLS == config.SMTPImplicitTLS {
		td := &tls.Dialer{NetDialer: d, Config: m.tlsConfig()}
		conn, err := td.DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, fmt.Errorf("notify: smtp connect (tls) %s: %w", addr, err)
		}
		return conn, nil
	}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("notify: smtp connect %s: %w", addr, err)
	}
	return conn, nil
}

func (m *Mailer) tlsConfig() *tls.Config {
	return &tls.Config{ServerName: m.cfg.Host, RootCAs: m.rootCAs, MinVersion: tls.VersionTLS12}
}

// render builds the RFC 5322 message: UTF-8 text, quoted-printable encoded.
func (m *Mailer) render(msg *Message) ([]byte, error) {
	id, err := randomHex(12)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	hdr := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	hdr("From", m.cfg.From)
	hdr("To", strings.Join(msg.To, ", "))
	hdr("Subject", mime.QEncoding.Encode("utf-8", headerSafe(msg.Subject)))
	hdr("Date", m.now().Format(time.RFC1123Z))
	hdr("Message-ID", "<"+id+"@"+m.heloName+">")
	hdr("MIME-Version", "1.0")
	hdr("Content-Type", "text/plain; charset=utf-8")
	hdr("Content-Transfer-Encoding", "quoted-printable")
	// Suppress vacation auto-replies to an unattended sender (RFC 3834).
	hdr("Auto-Submitted", "auto-generated")
	b.WriteString("\r\n")

	qp := quotedprintable.NewWriter(&b)
	if _, err := qp.Write([]byte(msg.Body)); err != nil {
		return nil, err
	}
	if err := qp.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// headerSafe collapses control characters (CR/LF included) to spaces so a
// value can never start a new header line.
func headerSafe(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
