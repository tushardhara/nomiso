// Package mail sends email: sign-in messages, and soon invitations.
// Callers use the Mailer interface; tests use Fake; the server uses SMTP or
// Resend, Dir in development, or Disabled (docs/mail.md).
package mail

import (
	"context"
	"errors"
	"sync"
)

// Message is one email to one recipient.
type Message struct {
	To      string
	Subject string
	Text    string
	HTML    string // optional
	// IdempotencyKey makes a retried send deliver at most once (Resend keeps
	// keys for 24 hours). Optional.
	IdempotencyKey string
}

// Mailer sends one message. Implementations must never log the body: sign-in
// messages carry a link and a code.
type Mailer interface {
	Send(ctx context.Context, m Message) error
}

// ErrNotConfigured is returned by Disabled.
var ErrNotConfigured = errors.New("mail: no mailer configured (set NOMISO_MAIL_PROVIDER; docs/mail.md)")

// Secret is a credential: it prints as [redacted], so a mailer or a
// configuration printed with %v or %+v does not show it.
type Secret string

func (Secret) String() string   { return "[redacted]" }
func (Secret) GoString() string { return `"[redacted]"` }

// Disabled refuses every send. The server uses it for
// NOMISO_MAIL_PROVIDER=disabled, and when nothing is configured: no sign-in
// code reaches anyone, so nobody can sign in.
type Disabled struct{}

// Send always fails with ErrNotConfigured.
func (Disabled) Send(context.Context, Message) error { return ErrNotConfigured }

// Fake records messages instead of sending them. Safe for concurrent use.
type Fake struct {
	mu   sync.Mutex
	sent []Message
	Err  error // returned by Send when set
}

// Send records m, or returns f.Err.
func (f *Fake) Send(_ context.Context, m Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Err != nil {
		return f.Err
	}
	f.sent = append(f.sent, m)
	return nil
}

// Sent returns a copy of every recorded message, oldest first.
func (f *Fake) Sent() []Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Message(nil), f.sent...)
}

// Last returns the most recent message and whether there was one.
func (f *Fake) Last() (Message, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) == 0 {
		return Message{}, false
	}
	return f.sent[len(f.sent)-1], true
}
