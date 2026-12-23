package notify

import "crypto/x509"

// SetRootCAs makes m trust pool for the server certificate (tests only).
func (m *Mailer) SetRootCAs(pool *x509.CertPool) { m.rootCAs = pool }

// NewDispatcherForTest is NewDispatcher with explicit queue bounds.
func NewDispatcherForTest(sender Sender, pending, active int) *Dispatcher {
	d := NewDispatcher(sender, nil)
	d.pending = make(chan struct{}, pending)
	d.active = make(chan struct{}, active)
	return d
}

// SetDialAddr makes m connect to addr while still naming cfg.Host to the
// server, so tests can stand in for a remote host (tests only).
func (m *Mailer) SetDialAddr(addr string) { m.dialAddr = addr }
