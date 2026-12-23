package notify_test

import (
	"context"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jdelic/artifactsd/internal/config"
	"github.com/jdelic/artifactsd/internal/notify"
	"github.com/jdelic/artifactsd/internal/notify/smtptest"
)

func mailerFor(srv *smtptest.Server, mode config.SMTPTLSMode, user, pass string) *notify.Mailer {
	m := notify.NewMailer(config.SMTP{
		Host: srv.Host, Port: srv.Port, From: "artifacts@example.com",
		Username: user, Password: pass, TLS: mode,
	}, "artifacts.example.com")
	m.SetRootCAs(srv.RootCAs)
	return m
}

func send(t *testing.T, m *notify.Mailer, msg *notify.Message) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return m.Send(ctx, msg)
}

// parse decodes a received message into headers and the decoded body.
func parse(t *testing.T, raw *smtptest.Message) (mail.Header, string) {
	t.Helper()
	msg, err := mail.ReadMessage(raw.Reader())
	if err != nil {
		t.Fatalf("parse message: %v\n%s", err, raw.Data)
	}
	if got := msg.Header.Get("Content-Transfer-Encoding"); got != "quoted-printable" {
		t.Fatalf("Content-Transfer-Encoding = %q", got)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
	if err != nil {
		t.Fatal(err)
	}
	return msg.Header, string(body)
}

func TestMailer_PlainDelivery(t *testing.T) {
	srv := smtptest.New(t, smtptest.Options{})
	m := mailerFor(srv, config.SMTPNoTLS, "", "")
	body := "Files:\n- résumé.pdf\n" + strings.Repeat("x", 200) + "\n.\n"
	if err := send(t, m, &notify.Message{
		To: []string{"a@example.com", "b@example.com"}, Subject: "Ünïcode subject", Body: body,
	}); err != nil {
		t.Fatal(err)
	}
	got := srv.Wait(t, 5*time.Second)
	if got.From != "artifacts@example.com" || strings.Join(got.To, ",") != "a@example.com,b@example.com" {
		t.Errorf("envelope: from %q to %v", got.From, got.To)
	}
	hdr, decoded := parse(t, got)
	subj, err := new(mime.WordDecoder).DecodeHeader(hdr.Get("Subject"))
	if err != nil || subj != "Ünïcode subject" {
		t.Errorf("Subject = %q (%v)", subj, err)
	}
	if hdr.Get("To") != "a@example.com, b@example.com" || hdr.Get("From") != "artifacts@example.com" {
		t.Errorf("headers: To %q From %q", hdr.Get("To"), hdr.Get("From"))
	}
	if hdr.Get("Auto-Submitted") != "auto-generated" || !strings.HasSuffix(hdr.Get("Message-Id"), "@artifacts.example.com>") {
		t.Errorf("headers: %v", hdr)
	}
	if decoded != body {
		t.Errorf("body = %q, want %q", decoded, body)
	}
}

// Plaintext mode sends credentials in the clear to whatever host is
// configured: the admin chose it, artifactsd does not second-guess it.
func TestMailer_PlaintextAuthToRemoteHost(t *testing.T) {
	srv := smtptest.New(t, smtptest.Options{Username: "u", Password: "p"})
	m := notify.NewMailer(config.SMTP{
		Host: "mail.example.com", Port: srv.Port, From: "artifacts@example.com",
		Username: "u", Password: "p", TLS: config.SMTPNoTLS,
	}, "artifacts.example.com")
	m.SetDialAddr(net.JoinHostPort(srv.Host, srv.PortString()))
	if err := send(t, m, &notify.Message{To: []string{"a@example.com"}, Subject: "s", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if got := srv.Wait(t, 5*time.Second); got.TLS || got.AuthUser != "u" {
		t.Errorf("TLS=%v AuthUser=%q, want plaintext and authenticated", got.TLS, got.AuthUser)
	}
}

func TestMailer_StartTLSWithAuth(t *testing.T) {
	srv := smtptest.New(t, smtptest.Options{TLS: smtptest.TLSStartTLS, Username: "u", Password: "p"})
	if err := send(t, mailerFor(srv, config.SMTPStartTLS, "u", "p"), &notify.Message{To: []string{"a@example.com"}, Subject: "s", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	got := srv.Wait(t, 5*time.Second)
	if !got.TLS || got.AuthUser != "u" {
		t.Errorf("TLS=%v AuthUser=%q, want TLS and authenticated", got.TLS, got.AuthUser)
	}
}

func TestMailer_ImplicitTLSWithAuth(t *testing.T) {
	srv := smtptest.New(t, smtptest.Options{TLS: smtptest.TLSImplicit, Username: "u", Password: "p"})
	if err := send(t, mailerFor(srv, config.SMTPImplicitTLS, "u", "p"), &notify.Message{To: []string{"a@example.com"}, Subject: "s", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if got := srv.Wait(t, 5*time.Second); !got.TLS || got.AuthUser != "u" {
		t.Errorf("TLS=%v AuthUser=%q", got.TLS, got.AuthUser)
	}
}

func TestMailer_StartTLSIsRequired(t *testing.T) {
	srv := smtptest.New(t, smtptest.Options{TLS: smtptest.TLSStartTLS, NoSTARTTLS: true})
	err := send(t, mailerFor(srv, config.SMTPStartTLS, "", ""), &notify.Message{To: []string{"a@example.com"}, Subject: "s", Body: "b"})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("err = %v, want STARTTLS refusal", err)
	}
	srv.ExpectNone(t, 100*time.Millisecond)
}

func TestMailer_UntrustedCertificateFails(t *testing.T) {
	srv := smtptest.New(t, smtptest.Options{TLS: smtptest.TLSImplicit})
	m := mailerFor(srv, config.SMTPImplicitTLS, "", "")
	m.SetRootCAs(nil) // system roots do not trust the test certificate
	if err := send(t, m, &notify.Message{To: []string{"a@example.com"}, Subject: "s", Body: "b"}); err == nil {
		t.Fatal("send to an untrusted certificate succeeded")
	}
}

func TestMailer_WrongCredentialsFail(t *testing.T) {
	srv := smtptest.New(t, smtptest.Options{TLS: smtptest.TLSStartTLS, Username: "u", Password: "p"})
	err := send(t, mailerFor(srv, config.SMTPStartTLS, "u", "wrong"), &notify.Message{To: []string{"a@example.com"}, Subject: "s", Body: "b"})
	if err == nil || !strings.Contains(err.Error(), "AUTH") {
		t.Fatalf("err = %v, want AUTH failure", err)
	}
}

func TestMailer_SubjectCannotInjectHeaders(t *testing.T) {
	srv := smtptest.New(t, smtptest.Options{})
	if err := send(t, mailerFor(srv, config.SMTPNoTLS, "", ""), &notify.Message{
		To: []string{"a@example.com"}, Subject: "hi\r\nBcc: evil@example.com\r\n\r\nbody", Body: "b",
	}); err != nil {
		t.Fatal(err)
	}
	hdr, _ := parse(t, srv.Wait(t, 5*time.Second))
	if hdr.Get("Bcc") != "" {
		t.Errorf("injected Bcc header: %v", hdr)
	}
}

// blockingSender blocks every Send until release is closed.
type blockingSender struct {
	mu      sync.Mutex
	sent    int
	release chan struct{}
}

func (b *blockingSender) Send(ctx context.Context, _ *notify.Message) error {
	<-b.release
	b.mu.Lock()
	b.sent++
	b.mu.Unlock()
	return nil
}

func TestDispatcher_BoundsPending(t *testing.T) {
	bs := &blockingSender{release: make(chan struct{})}
	d := notify.NewDispatcherForTest(bs, 2, 1)
	msg := &notify.Message{To: []string{"a@example.com"}}
	for i := range 2 {
		if !d.Dispatch(msg) {
			t.Fatalf("message %d must be queued", i+1)
		}
	}
	if d.Dispatch(msg) {
		t.Fatal("third message queued past the pending bound")
	}
	close(bs.release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		bs.mu.Lock()
		n := bs.sent
		bs.mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("sent %d, want 2", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Capacity is released after delivery.
	deadline = time.Now().Add(5 * time.Second)
	for !d.Dispatch(msg) {
		if time.Now().After(deadline) {
			t.Fatal("queue never drained")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
