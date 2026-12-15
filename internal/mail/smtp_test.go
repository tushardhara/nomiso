package mail

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"math/big"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	netmail "net/mail"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"
)

// testCert is a certificate for 127.0.0.1 made in memory, and a pool that
// trusts it.
func testCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

// fakeSMTP is an SMTP server on 127.0.0.1 that speaks just enough: EHLO,
// STARTTLS, AUTH PLAIN, MAIL, RCPT, DATA, QUIT. It records what it saw.
type fakeSMTP struct {
	t        *testing.T
	ln       net.Listener
	cert     tls.Certificate
	pool     *x509.CertPool
	implicit bool   // TLS from the first byte
	noTLS    bool   // do not offer STARTTLS
	password string // AUTH accepts user "nomiso" with this; a wrong one gets a 535 quoting it
	reject   bool   // refuse every message with a 554 quoting its body

	mu  sync.Mutex
	got seen
}

// seen is what the server saw.
type seen struct {
	conns       int
	authed      bool
	authOverTLS bool
	tlsAtMail   bool
	from, rcpt  string
	data        string
}

func newFakeSMTP(t *testing.T, f *fakeSMTP) *fakeSMTP {
	t.Helper()
	f.t = t
	f.cert, f.pool = testCert(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.ln = ln
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.got.conns++
			f.mu.Unlock()
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeSMTP) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

// client is an SMTP mailer for this server.
func (f *fakeSMTP) client(mode string) *SMTP {
	return &SMTP{Host: "127.0.0.1", Port: f.port(), Username: "nomiso", Password: "s3cret-pw", TLS: mode,
		From: "Nōmiso <signin@example.com>", rootCAs: f.pool}
}

func (f *fakeSMTP) serve(c net.Conn) {
	defer func() { c.Close() }()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	isTLS := false
	if f.implicit {
		c = tls.Server(c, &tls.Config{Certificates: []tls.Certificate{f.cert}})
		isTLS = true
	}
	r := textproto.NewReader(bufio.NewReader(c))
	say := func(s string) { io.WriteString(c, s+"\r\n") }
	say("220 fake ESMTP")
	for {
		line, err := r.ReadLine()
		if err != nil {
			return
		}
		verb, arg, _ := strings.Cut(line, " ")
		switch strings.ToUpper(verb) {
		case "EHLO", "HELO":
			if !f.noTLS && !isTLS {
				say("250-fake")
				say("250-STARTTLS")
			} else {
				say("250-fake")
			}
			say("250 AUTH PLAIN")
		case "STARTTLS":
			say("220 go ahead")
			c = tls.Server(c, &tls.Config{Certificates: []tls.Certificate{f.cert}})
			r = textproto.NewReader(bufio.NewReader(c))
			isTLS = true
		case "AUTH":
			mech, b64, _ := strings.Cut(arg, " ")
			raw, _ := base64.StdEncoding.DecodeString(b64)
			if mech != "PLAIN" || string(raw) != "\x00nomiso\x00"+f.password {
				// A careless server: its error quotes what it was sent.
				say("535 5.7.8 bad credentials " + b64 + " " + strings.ReplaceAll(string(raw), "\x00", " "))
				return
			}
			f.mu.Lock()
			f.got.authed, f.got.authOverTLS = true, isTLS
			f.mu.Unlock()
			say("235 2.7.0 ok")
		case "MAIL":
			f.mu.Lock()
			f.got.from, f.got.tlsAtMail = arg, isTLS
			f.mu.Unlock()
			say("250 ok")
		case "RCPT":
			f.mu.Lock()
			f.got.rcpt = arg
			f.mu.Unlock()
			say("250 ok")
		case "DATA":
			say("354 go ahead")
			b, err := io.ReadAll(r.DotReader())
			if err != nil {
				return
			}
			if f.reject {
				say("554 5.7.1 rejected, suspicious link: " + strings.ReplaceAll(string(b), "\n", " "))
				continue
			}
			f.mu.Lock()
			f.got.data = string(b)
			f.mu.Unlock()
			say("250 queued")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("502 not here")
		}
	}
}

func (f *fakeSMTP) seen() seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.got
}

// A body with what quoted-printable and SMTP must carry intact: "=" (the
// sign-in link has ?t=), a line longer than 76 characters, a line starting
// with "." and non-ASCII text. It ends with a newline, as every SMTP body does.
const body = "Your Nōmiso sign-in code is:\n\n    123456\n\n" +
	"open https://nomiso.example.com/signin/link?t=abc_DEF-123 in the same browser; this line is long enough to need a soft line break\n" +
	".a line starting with a dot\n.\nlast line\n"

func parse(t *testing.T, data string) *netmail.Message {
	t.Helper()
	msg, err := netmail.ReadMessage(strings.NewReader(data))
	if err != nil {
		t.Fatalf("message does not parse: %v\n%s", err, data)
	}
	return msg
}

func decodeQP(t *testing.T, r io.Reader) string {
	t.Helper()
	b, err := io.ReadAll(quotedprintable.NewReader(r))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// STARTTLS first, then AUTH and the message over TLS, with minimal correct
// headers and the body intact.
func TestSMTPStartTLSThenAuth(t *testing.T) {
	f := newFakeSMTP(t, &fakeSMTP{password: "s3cret-pw"})
	subject := "Your Nōmiso sign-in"
	if err := f.client(SMTPStartTLS).Send(context.Background(), Message{To: "ada@example.com", Subject: subject, Text: body}); err != nil {
		t.Fatal(err)
	}
	s := f.seen()
	if !s.authed || !s.authOverTLS || !s.tlsAtMail {
		t.Fatalf("authed %v, AUTH over TLS %v, MAIL over TLS %v", s.authed, s.authOverTLS, s.tlsAtMail)
	}
	if !strings.HasPrefix(s.from, "FROM:<signin@example.com>") || s.rcpt != "TO:<ada@example.com>" {
		t.Fatalf("envelope %q %q", s.from, s.rcpt)
	}
	msg := parse(t, s.data)
	h := msg.Header
	if raw := h.Get("Subject"); raw == subject || !strings.HasPrefix(raw, "=?utf-8?q?") {
		t.Errorf("raw Subject %q: want it RFC 2047 encoded", raw)
	}
	if got, err := new(mime.WordDecoder).DecodeHeader(h.Get("Subject")); err != nil || got != subject {
		t.Errorf("Subject decodes to %q, %v", got, err)
	}
	if from, err := h.AddressList("From"); err != nil || len(from) != 1 || from[0].Name != "Nōmiso" || from[0].Address != "signin@example.com" {
		t.Errorf("From %q: %v %v", h.Get("From"), from, err)
	}
	if to, err := h.AddressList("To"); err != nil || len(to) != 1 || to[0].Address != "ada@example.com" {
		t.Errorf("To %q: %v", h.Get("To"), err)
	}
	if d, err := h.Date(); err != nil || time.Since(d) > time.Minute {
		t.Errorf("Date %q: %v", h.Get("Date"), err)
	}
	if id := h.Get("Message-ID"); !strings.HasPrefix(id, "<") || !strings.HasSuffix(id, "@example.com>") || len(id) < 40 {
		t.Errorf("Message-ID %q", id)
	}
	if h.Get("MIME-Version") != "1.0" || h.Get("Content-Type") != "text/plain; charset=UTF-8" || h.Get("Content-Transfer-Encoding") != "quoted-printable" {
		t.Errorf("MIME headers %v", h)
	}
	if got := decodeQP(t, msg.Body); got != body {
		t.Errorf("body changed:\n got %q\nwant %q", got, body)
	}
	for _, line := range strings.Split(s.data, "\n") {
		if len(line) > 78 {
			t.Errorf("line over 78 characters: %q", line)
		}
	}
}

// Implicit TLS (port 465 style), here with HTML: multipart/alternative.
func TestSMTPImplicitTLS(t *testing.T) {
	f := newFakeSMTP(t, &fakeSMTP{implicit: true, password: "s3cret-pw"})
	html := `<p>Code <b>123456</b> — <a href="https://nomiso.example.com/signin/link?t=x">sign in</a></p>`
	if err := f.client(SMTPImplicit).Send(context.Background(), Message{To: "ada@example.com", Subject: "Sign in", Text: body, HTML: html}); err != nil {
		t.Fatal(err)
	}
	s := f.seen()
	if !s.authOverTLS || !s.tlsAtMail {
		t.Fatalf("not over TLS: %+v", s)
	}
	msg := parse(t, s.data)
	if msg.Header.Get("Subject") != "Sign in" {
		t.Errorf("ASCII subject %q changed", msg.Header.Get("Subject"))
	}
	mt, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/alternative" {
		t.Fatalf("Content-Type %q", msg.Header.Get("Content-Type"))
	}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	var got []string
	for {
		p, err := mr.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if p.Header.Get("Content-Transfer-Encoding") != "quoted-printable" {
			t.Errorf("part %v", p.Header)
		}
		got = append(got, p.Header.Get("Content-Type"), decodeQP(t, p))
	}
	want := []string{"text/plain; charset=UTF-8", body, "text/html; charset=UTF-8", html}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("parts:\n got %q\nwant %q", got, want)
	}
}

// starttls never falls back to plain text: a server that does not offer
// STARTTLS gets neither the credentials nor the message.
func TestSMTPRequiresSTARTTLS(t *testing.T) {
	f := newFakeSMTP(t, &fakeSMTP{noTLS: true, password: "s3cret-pw"})
	err := f.client(SMTPStartTLS).Send(context.Background(), Message{To: "ada@example.com", Subject: "s", Text: "code 123456"})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("err = %v", err)
	}
	if s := f.seen(); s.authed || s.from != "" || s.data != "" {
		t.Fatalf("sent without TLS: %+v", s)
	}
}

// TLS none: allowed to a server on this machine (a local Mailpit), refused
// for any other host before anything is dialled.
func TestSMTPNoneOnlyLoopback(t *testing.T) {
	f := newFakeSMTP(t, &fakeSMTP{noTLS: true})
	local := &SMTP{Host: "127.0.0.1", Port: f.port(), TLS: SMTPNone, From: "signin@example.com"}
	if err := local.Send(context.Background(), Message{To: "ada@example.com", Subject: "s", Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	if s := f.seen(); s.data == "" || s.authed {
		t.Fatalf("local none: %+v", s)
	}
	for _, host := range []string{"smtp.example.com", "192.0.2.1", ""} {
		remote := &SMTP{Host: host, Port: 25, TLS: SMTPNone, From: "signin@example.com"}
		if err := remote.Send(context.Background(), Message{To: "ada@example.com", Text: "hi"}); err == nil || !strings.Contains(err.Error(), "this machine") {
			t.Errorf("%q: err = %v", host, err)
		}
	}
	// AUTH without TLS: net/smtp sends it only to these three names.
	for host, ok := range map[string]bool{"localhost": true, "127.0.0.1": true, "::1": true, "127.0.0.2": false} {
		s := &SMTP{Host: host, Username: "nomiso", Password: "pw", TLS: SMTPNone, From: "signin@example.com"}
		if err := s.Check(); (err == nil) != ok {
			t.Errorf("AUTH over none to %s: %v", host, err)
		}
	}
	for _, mode := range []string{"", "tls", "STARTTLS"} {
		if err := (&SMTP{Host: "127.0.0.1", TLS: mode, From: "signin@example.com"}).Check(); err == nil {
			t.Errorf("TLS %q accepted", mode)
		}
	}
}

// CR or LF in a header value is refused before connecting.
func TestSMTPHeaderInjection(t *testing.T) {
	f := newFakeSMTP(t, &fakeSMTP{password: "s3cret-pw"})
	for _, c := range []struct {
		from string
		m    Message
	}{
		{"", Message{To: "ada@example.com\r\nBcc: eve@example.com", Subject: "s"}},
		{"", Message{To: "ada@example.com\nBcc: eve@example.com", Subject: "s"}},
		{"", Message{To: "ada@example.com", Subject: "s\r\nBcc: eve@example.com"}},
		{"", Message{To: "ada@example.com", Subject: "s\rX-Evil: 1"}},
		{"signin@example.com\nBcc: eve@example.com", Message{To: "ada@example.com", Subject: "s"}},
		{"", Message{To: "ada@example.com, eve@example.com", Subject: "s"}},
	} {
		s := f.client(SMTPStartTLS)
		if c.from != "" {
			s.From = c.from
		}
		if err := s.Send(context.Background(), c.m); err == nil {
			t.Errorf("sent %q from %q", c.m, s.From)
		}
	}
	if s := f.seen(); s.conns != 0 {
		t.Fatalf("%d connections made", s.conns)
	}
}

// A refused AUTH reports the reply code, never the password, even when the
// server quotes what it was sent.
func TestSMTPPasswordNotInErrors(t *testing.T) {
	f := newFakeSMTP(t, &fakeSMTP{password: "the-right-one"})
	c := f.client(SMTPStartTLS)
	err := c.Send(context.Background(), Message{To: "ada@example.com", Subject: "s", Text: "code 123456"})
	if err == nil || !strings.Contains(err.Error(), "535") {
		t.Fatalf("err = %v", err)
	}
	for _, leak := range []string{"s3cret-pw", base64.StdEncoding.EncodeToString([]byte("\x00nomiso\x00s3cret-pw")), "123456"} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("error %q contains %q", err, leak)
		}
	}
	for _, v := range []string{"%v", "%+v", "%#v"} {
		if strings.Contains(fmt.Sprintf(v, c), "s3cret-pw") {
			t.Fatalf("%s of the mailer shows the password", v)
		}
	}
}

// A refused message reports the reply code, not the server's text, which
// here quotes the body with its code and link.
func TestSMTPRefusedMessageHidesBody(t *testing.T) {
	f := newFakeSMTP(t, &fakeSMTP{password: "s3cret-pw", reject: true})
	err := f.client(SMTPStartTLS).Send(context.Background(), Message{To: "ada@example.com", Subject: "s", Text: body})
	if err == nil || !strings.Contains(err.Error(), "554") {
		t.Fatalf("err = %v", err)
	}
	for _, leak := range []string{"123456", "abc_DEF-123", "suspicious"} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("error %q contains %q", err, leak)
		}
	}
}

// A server that never answers: Send gives up when the context ends.
func TestSMTPHonoursContext(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close() // silent until the test ends
		}
	}()
	s := &SMTP{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, TLS: SMTPStartTLS, From: "signin@example.com"}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = s.Send(ctx, Message{To: "ada@example.com", Subject: "s", Text: "hi"})
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("err = %v after %v", err, time.Since(start))
	}
}
