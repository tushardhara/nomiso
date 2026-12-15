package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	netmail "net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// TLS modes for SMTP (NOMISO_SMTP_TLS).
const (
	SMTPStartTLS = "starttls" // connect, then STARTTLS, which the server must offer (port 587)
	SMTPImplicit = "implicit" // TLS from the first byte (port 465)
	SMTPNone     = "none"     // no TLS: only for a server on this machine, such as a local Mailpit
)

// SMTPTimeout bounds one send: connecting, TLS, AUTH and DATA together. A
// shorter deadline on the caller's context wins.
const SMTPTimeout = 30 * time.Second

// SMTP sends through a standard SMTP server (RFC 5321) with net/smtp, one
// connection per message. SMTP has no idempotency key: a send retried after
// an error the server did not report back may deliver twice.
//
// What net/smtp does, checked with `go doc net/smtp` and its source on Go
// 1.26.4 (15 Dec 2026), and what this relies on:
//   - PlainAuth sends the credentials only when the connection is TLS (after
//     StartTLS, or NewClient on a *tls.Conn) or the server name given to
//     NewClient is literally "localhost", "127.0.0.1" or "::1"; otherwise
//     Auth fails without sending them ("unencrypted connection"). It also
//     fails when that name differs from PlainAuth's host, so both get Host.
//     So Check allows TLS none with AUTH only to those three names, though
//     none without AUTH is allowed for any loopback address.
//   - StartTLS works only when the server offers STARTTLS. Unlike
//     smtp.SendMail, which uses STARTTLS only when offered, starttls here
//     fails when it is not: credentials and codes never go out in clear.
//   - Mail and Rcpt refuse CR and LF; Mail adds BODY=8BITMIME and SMTPUTF8
//     when the server offers them. The body here is 7-bit anyway.
//   - The package takes no context: the deadline and cancellation are put on
//     the connection here. Hello defaults to "localhost".
//
// Errors never carry the body or the password: a refused AUTH or a refused
// message reports only the server's reply code, since its text may quote
// what was sent (a content filter quoting the sign-in link, say).
type SMTP struct {
	Host     string
	Port     int
	Username string // empty: no AUTH
	Password Secret
	TLS      string // SMTPStartTLS, SMTPImplicit or SMTPNone
	From     string // such as "Nōmiso <signin@example.com>"

	rootCAs *x509.CertPool // tests: trust a test certificate; nil is the system's
}

// Check reports a setting Send would refuse: an unknown TLS mode, TLS none
// to a host that is not this machine, or a From that is not one address.
func (s *SMTP) Check() error {
	switch s.TLS {
	case SMTPStartTLS, SMTPImplicit:
	case SMTPNone:
		if !loopback(s.Host) {
			return fmt.Errorf("mail: smtp: TLS %q is allowed only for a server on this machine (localhost or a loopback address), not %q", s.TLS, s.Host)
		}
		if s.Username != "" && s.Host != "localhost" && s.Host != "127.0.0.1" && s.Host != "::1" {
			return fmt.Errorf("mail: smtp: AUTH without TLS goes only to localhost, 127.0.0.1 or ::1 (net/smtp), not %q", s.Host)
		}
	default:
		return fmt.Errorf("mail: smtp: TLS %q: want %s, %s or %s", s.TLS, SMTPStartTLS, SMTPImplicit, SMTPNone)
	}
	if strings.ContainsAny(s.From, "\r\n") {
		return errors.New("mail: smtp: CR or LF in the From address")
	}
	if _, err := netmail.ParseAddress(s.From); err != nil {
		return fmt.Errorf("mail: smtp: From %q is not one address: %w", s.From, err)
	}
	return nil
}

func loopback(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// Send delivers m. It returns nil once the server has accepted the message.
func (s *SMTP) Send(ctx context.Context, m Message) error {
	if err := s.Check(); err != nil {
		return err
	}
	if strings.ContainsAny(m.To, "\r\n") || strings.ContainsAny(m.Subject, "\r\n") {
		return errors.New("mail: smtp: CR or LF in the To address or Subject")
	}
	from, _ := netmail.ParseAddress(s.From) // Check parsed it
	to, err := netmail.ParseAddress(m.To)
	if err != nil {
		return fmt.Errorf("mail: smtp: To is not one address: %w", err)
	}
	msg, err := message(from, to, m, time.Now())
	if err != nil {
		return err
	}

	deadline := time.Now().Add(SMTPTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	tlsConf := &tls.Config{ServerName: s.Host, RootCAs: s.rootCAs}
	addr := net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	var conn net.Conn
	if s.TLS == SMTPImplicit {
		conn, err = (&tls.Dialer{Config: tlsConf}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("mail: smtp: connect to %s: %w", addr, err)
	}
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	if err := conn.SetDeadline(deadline); err != nil {
		conn.Close()
		return fmt.Errorf("mail: smtp: %w", err)
	}
	if err := s.deliver(conn, tlsConf, from.Address, to.Address, msg); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("mail: smtp: %w (%v)", ctx.Err(), err)
		}
		return err
	}
	return nil
}

func (s *SMTP) deliver(conn net.Conn, tlsConf *tls.Config, from, to string, msg []byte) error {
	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("mail: smtp: greeting: %w", err)
	}
	defer c.Close()
	if s.TLS == SMTPStartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("mail: smtp: %s does not offer STARTTLS; for a port 465 server use TLS %s", s.Host, SMTPImplicit)
		}
		if err := c.StartTLS(tlsConf); err != nil {
			return fmt.Errorf("mail: smtp: STARTTLS: %w", err)
		}
	}
	if s.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", s.Username, string(s.Password), s.Host)); err != nil {
			return codeOnly("AUTH", err)
		}
	}
	if err := c.Mail(from); err != nil {
		return fmt.Errorf("mail: smtp: MAIL FROM: %w", err)
	}
	if err := c.Rcpt(to); err != nil {
		return fmt.Errorf("mail: smtp: RCPT TO: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail: smtp: DATA: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("mail: smtp: DATA: %w", err)
	}
	if err := w.Close(); err != nil {
		return codeOnly("message", err)
	}
	// Accepted. A failed QUIT must not make the caller send it again.
	_ = c.Quit()
	return nil
}

// codeOnly reports a server's refusal by its reply code alone.
func codeOnly(what string, err error) error {
	var te *textproto.Error
	if errors.As(err, &te) {
		return fmt.Errorf("mail: smtp: %s refused with code %d", what, te.Code)
	}
	return fmt.Errorf("mail: smtp: %s: %w", what, err)
}

// message is the RFC 5322 message: the minimal headers and a quoted-printable
// UTF-8 body, multipart/alternative when there is HTML.
func message(from, to *netmail.Address, m Message, now time.Time) ([]byte, error) {
	var b bytes.Buffer
	header := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	header("From", from.String()) // String encodes a non-ASCII name (RFC 2047)
	header("To", to.String())
	header("Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	header("Date", now.Format(time.RFC1123Z))
	header("Message-ID", "<"+hex.EncodeToString(randomBytes(16))+"@"+from.Address[strings.LastIndex(from.Address, "@")+1:]+">")
	header("MIME-Version", "1.0")
	if m.HTML == "" {
		header("Content-Type", "text/plain; charset=UTF-8")
		header("Content-Transfer-Encoding", "quoted-printable")
		b.WriteString("\r\n")
		if err := writeQP(&b, m.Text); err != nil {
			return nil, err
		}
		return b.Bytes(), nil
	}
	parts := multipart.NewWriter(&b)
	header("Content-Type", mime.FormatMediaType("multipart/alternative", map[string]string{"boundary": parts.Boundary()}))
	b.WriteString("\r\n")
	for _, p := range [][2]string{{"text/plain; charset=UTF-8", m.Text}, {"text/html; charset=UTF-8", m.HTML}} {
		w, err := parts.CreatePart(textproto.MIMEHeader{"Content-Type": {p[0]}, "Content-Transfer-Encoding": {"quoted-printable"}})
		if err != nil {
			return nil, fmt.Errorf("mail: smtp: %w", err)
		}
		if err := writeQP(w, p[1]); err != nil {
			return nil, err
		}
	}
	if err := parts.Close(); err != nil {
		return nil, fmt.Errorf("mail: smtp: %w", err)
	}
	return b.Bytes(), nil
}

// writeQP writes s quoted-printable, its line breaks as CRLF.
func writeQP(w io.Writer, s string) error {
	q := quotedprintable.NewWriter(w)
	if _, err := q.Write([]byte(s)); err != nil {
		return fmt.Errorf("mail: smtp: %w", err)
	}
	if err := q.Close(); err != nil {
		return fmt.Errorf("mail: smtp: %w", err)
	}
	return nil
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b) // never fails (crypto/rand, Go 1.24+)
	return b
}
