package notify

import (
	"context"
	"log/slog"
	"time"
)

// Dispatcher defaults.
const (
	// maxPending bounds messages accepted but not yet sent. Beyond it new
	// messages are dropped (and logged) instead of piling up goroutines, e.g.
	// when the SMTP server hangs or an upload link is hammered.
	maxPending = 64
	// maxActive bounds concurrent SMTP conversations.
	maxActive = 2
	// sendTimeout bounds one SMTP conversation.
	sendTimeout = 2 * time.Minute
)

// Dispatcher sends messages in the background so a caller (an upload
// response) never waits on the mail server. Delivery is best effort: failures
// are logged, not retried, and messages still pending at shutdown are lost.
type Dispatcher struct {
	sender  Sender
	log     *slog.Logger
	pending chan struct{}
	active  chan struct{}
	timeout time.Duration
}

// NewDispatcher returns a Dispatcher delivering through sender. A nil logger
// discards log output.
func NewDispatcher(sender Sender, logger *slog.Logger) *Dispatcher {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Dispatcher{
		sender:  sender,
		log:     logger,
		pending: make(chan struct{}, maxPending),
		active:  make(chan struct{}, maxActive),
		timeout: sendTimeout,
	}
}

// Dispatch queues msg for delivery and returns immediately. It reports false
// when the queue is full and msg was dropped.
func (d *Dispatcher) Dispatch(msg *Message) bool {
	select {
	case d.pending <- struct{}{}:
	default:
		d.log.Warn("notify: queue full, dropping email", "recipients", len(msg.To), "subject", msg.Subject)
		return false
	}
	go func() {
		defer func() { <-d.pending }()
		d.active <- struct{}{}
		defer func() { <-d.active }()
		ctx, cancel := context.WithTimeout(context.Background(), d.timeout)
		defer cancel()
		if err := d.sender.Send(ctx, msg); err != nil {
			d.log.Error("notify: sending email failed", "recipients", len(msg.To), "subject", msg.Subject, "error", err)
			return
		}
		d.log.Debug("notify: email sent", "recipients", len(msg.To), "subject", msg.Subject)
	}()
	return true
}
