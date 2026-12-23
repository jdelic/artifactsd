// Package smtptest runs a minimal in-process SMTP server for tests. It speaks
// just enough of RFC 5321 for net/smtp (EHLO, STARTTLS, AUTH PLAIN, MAIL,
// RCPT, DATA, RSET, NOOP, QUIT) and records every accepted message.
package smtptest

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"math/big"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TLS modes, matching config.SMTPTLSMode values.
const (
	TLSNone     = "none"
	TLSStartTLS = "starttls"
	TLSImplicit = "tls"
)

// Options configure a Server.
type Options struct {
	// TLS is TLSNone (default), TLSStartTLS or TLSImplicit.
	TLS string
	// Username/Password, when set, are the only accepted AUTH PLAIN
	// credentials, and MAIL is refused until the client authenticates.
	Username, Password string
	// NoSTARTTLS stops the server from offering STARTTLS even in TLSStartTLS
	// mode (simulates a downgrade).
	NoSTARTTLS bool
}

// Message is one accepted message.
type Message struct {
	From string
	To   []string
	// Data is the raw message (headers and body) with dot-stuffing removed.
	Data string
	// TLS reports whether the message arrived over TLS.
	TLS bool
	// AuthUser is the authenticated user, if any.
	AuthUser string
}

// Server is a running fake SMTP server.
type Server struct {
	Host string
	Port int
	// RootCAs trusts the server certificate (TLS modes only).
	RootCAs *x509.CertPool
	// Messages receives every accepted message.
	Messages chan *Message

	opts Options
	ln   net.Listener
	cert tls.Certificate
}

// New starts a server on 127.0.0.1 and stops it on t.Cleanup.
func New(t testing.TB, opts Options) *Server {
	t.Helper()
	if opts.TLS == "" {
		opts.TLS = TLSNone
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("smtptest: listen: %v", err)
	}
	s := &Server{Host: "127.0.0.1", Messages: make(chan *Message, 64), opts: opts}
	if opts.TLS != TLSNone {
		s.cert, s.RootCAs = selfSigned(t)
	}
	if opts.TLS == TLSImplicit {
		ln = tls.NewListener(ln, s.tlsConfig())
	}
	s.ln = ln
	s.Port = ln.Addr().(*net.TCPAddr).Port
	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

// PortString is Port as a string, convenient for environment maps.
func (s *Server) PortString() string { return strconv.Itoa(s.Port) }

// Wait returns the next accepted message, failing the test after timeout.
func (s *Server) Wait(t testing.TB, timeout time.Duration) *Message {
	t.Helper()
	select {
	case m := <-s.Messages:
		return m
	case <-time.After(timeout):
		t.Fatal("smtptest: no message received")
		return nil
	}
}

// ExpectNone fails the test if a message arrives within d.
func (s *Server) ExpectNone(t testing.TB, d time.Duration) {
	t.Helper()
	select {
	case m := <-s.Messages:
		t.Fatalf("smtptest: unexpected message to %v:\n%s", m.To, m.Data)
	case <-time.After(d):
	}
}

func (s *Server) tlsConfig() *tls.Config {
	return &tls.Config{Certificates: []tls.Certificate{s.cert}, MinVersion: tls.VersionTLS12}
}

func (s *Server) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handle(conn)
	}
}

// session is the per-connection state.
type session struct {
	conn     net.Conn
	tp       *textproto.Conn
	tls      bool
	authUser string
	from     string
	to       []string
}

func (s *Server) handle(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	_, isTLS := conn.(*tls.Conn)
	ss := &session{conn: conn, tp: textproto.NewConn(conn), tls: isTLS}
	_ = ss.tp.PrintfLine("220 smtptest ready")
	for {
		line, err := ss.tp.ReadLine()
		if err != nil {
			return
		}
		verb, arg, _ := strings.Cut(line, " ")
		switch strings.ToUpper(verb) {
		case "EHLO", "HELO":
			s.ehlo(ss)
		case "STARTTLS":
			if !s.offersSTARTTLS(ss) {
				_ = ss.tp.PrintfLine("502 not supported")
				continue
			}
			_ = ss.tp.PrintfLine("220 go ahead")
			tc := tls.Server(ss.conn, s.tlsConfig())
			if err := tc.Handshake(); err != nil {
				return
			}
			ss.conn, ss.tp, ss.tls = tc, textproto.NewConn(tc), true
		case "AUTH":
			s.auth(ss, arg)
		case "MAIL":
			if s.opts.Username != "" && ss.authUser == "" {
				_ = ss.tp.PrintfLine("530 authentication required")
				continue
			}
			ss.from = addrArg(arg)
			ss.to = nil
			_ = ss.tp.PrintfLine("250 ok")
		case "RCPT":
			ss.to = append(ss.to, addrArg(arg))
			_ = ss.tp.PrintfLine("250 ok")
		case "DATA":
			_ = ss.tp.PrintfLine("354 end with .")
			data, err := io.ReadAll(ss.tp.DotReader())
			if err != nil {
				return
			}
			s.Messages <- &Message{From: ss.from, To: ss.to, Data: string(data), TLS: ss.tls, AuthUser: ss.authUser}
			_ = ss.tp.PrintfLine("250 queued")
		case "RSET", "NOOP":
			_ = ss.tp.PrintfLine("250 ok")
		case "QUIT":
			_ = ss.tp.PrintfLine("221 bye")
			return
		default:
			_ = ss.tp.PrintfLine("502 unknown command")
		}
	}
}

func (s *Server) offersSTARTTLS(ss *session) bool {
	return s.opts.TLS == TLSStartTLS && !s.opts.NoSTARTTLS && !ss.tls
}

func (s *Server) ehlo(ss *session) {
	lines := []string{"smtptest"}
	if s.offersSTARTTLS(ss) {
		lines = append(lines, "STARTTLS")
	}
	if s.opts.Username != "" {
		lines = append(lines, "AUTH PLAIN")
	}
	for i, l := range lines {
		sep := "-"
		if i == len(lines)-1 {
			sep = " "
		}
		_ = ss.tp.PrintfLine("250%s%s", sep, l)
	}
}

func (s *Server) auth(ss *session, arg string) {
	mech, resp, _ := strings.Cut(arg, " ")
	if !strings.EqualFold(mech, "PLAIN") {
		_ = ss.tp.PrintfLine("504 unsupported mechanism")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(resp)
	if err != nil {
		_ = ss.tp.PrintfLine("501 bad encoding")
		return
	}
	parts := strings.Split(string(raw), "\x00")
	if len(parts) != 3 || parts[1] != s.opts.Username || parts[2] != s.opts.Password {
		_ = ss.tp.PrintfLine("535 authentication failed")
		return
	}
	ss.authUser = parts[1]
	_ = ss.tp.PrintfLine("235 authenticated")
}

// addrArg extracts the address from "FROM:<a@b>" / "TO:<a@b>".
func addrArg(arg string) string {
	_, v, _ := strings.Cut(arg, ":")
	v = strings.TrimSpace(v)
	if i := strings.IndexByte(v, ' '); i >= 0 {
		v = v[:i] // drop ESMTP parameters such as BODY=8BITMIME
	}
	return strings.TrimSuffix(strings.TrimPrefix(v, "<"), ">")
}

// selfSigned makes a certificate for 127.0.0.1 and a pool trusting it.
func selfSigned(t testing.TB) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("smtptest: key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "smtptest"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("smtptest: cert: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("smtptest: parse cert: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}

// Reader returns a bufio.Reader over the message data, e.g. for net/mail.
func (m *Message) Reader() *bufio.Reader { return bufio.NewReader(strings.NewReader(m.Data)) }
