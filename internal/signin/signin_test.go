package signin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/store"
)

const publicURL = "https://nomiso.example.com"

type env struct {
	t      *testing.T
	h      *Handler
	st     *store.Store
	mailer *mail.Fake
	now    time.Time
	logs   *bytes.Buffer
	mu     sync.Mutex
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, mailer: &mail.Fake{}, now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC), logs: &bytes.Buffer{}}
	clock := func() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now }
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), store.WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e.st = st
	e.h = &Handler{Store: st, Mailer: e.mailer, PublicURL: publicURL, Now: clock,
		Logf: func(f string, a ...any) { e.mu.Lock(); fmt.Fprintf(e.logs, f+"\n", a...); e.mu.Unlock() }}
	if _, err := st.AddPerson(context.Background(), "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) advance(d time.Duration) { e.mu.Lock(); e.now = e.now.Add(d); e.mu.Unlock() }

// browser keeps cookies by hand: httptest is plain HTTP and the cookies are Secure.
type browser struct {
	e       *env
	cookies map[string]string
}

func (e *env) browser() *browser { return &browser{e: e, cookies: map[string]string{}} }

func (b *browser) do(method, target string, form url.Values) *httptest.ResponseRecorder {
	b.e.t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	r := httptest.NewRequest(method, publicURL+target, body)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", publicURL)
	}
	for k, v := range b.cookies {
		r.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	w := httptest.NewRecorder()
	b.e.h.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	b.e.h.Wait()
	return w
}

func (b *browser) start(email string) *httptest.ResponseRecorder {
	return b.do("POST", "/signin", url.Values{"email": {email}})
}

var (
	codeRE = regexp.MustCompile(`\b(\d{6})\b`)
	linkRE = regexp.MustCompile(`/signin/link\?t=([A-Za-z0-9_-]+)`)
)

func (e *env) lastMail() (code, token string) {
	e.t.Helper()
	m, ok := e.mailer.Last()
	if !ok {
		e.t.Fatal("no mail sent")
	}
	c, l := codeRE.FindStringSubmatch(m.Text), linkRE.FindStringSubmatch(m.Text)
	if c == nil || l == nil {
		e.t.Fatalf("mail without code or link: %q", m.Text)
	}
	return c[1], l[1]
}

func wantSession(t *testing.T, b *browser, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("status %d location %q body %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	tok := b.cookies[SessionCookie]
	if tok == "" {
		t.Fatal("no session cookie")
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	if p, ok := b.e.h.SessionPerson(r); !ok || p.Name != "ada" {
		t.Fatalf("session person = %+v, %v", p, ok)
	}
}

func TestCodeSignsIn(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.start(" ADA@example.com ")
	code, _ := e.lastMail()
	if m, _ := e.mailer.Last(); m.To != "ada@example.com" || m.IdempotencyKey == "" {
		t.Fatalf("mail = %+v", m)
	}
	w := b.do("POST", "/signin/code", url.Values{"code": {code[:3] + " " + code[3:]}})
	wantSession(t, b, w)

	// Single use.
	w = b.do("POST", "/signin/code", url.Values{"code": {code}})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("reused code: status %d", w.Code)
	}
}

func TestUnknownAddressLooksTheSame(t *testing.T) {
	e := newEnv(t)
	if _, err := e.st.AddPerson(context.Background(), "bo", "bo@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DisablePerson(context.Background(), "bo"); err != nil {
		t.Fatal(err)
	}
	strip := regexp.MustCompile(`nonce[-=]"?[A-Za-z0-9_-]+`)
	type step struct {
		method, path string
		form         url.Values
	}
	wrong := url.Values{"code": {"000000"}}
	steps := []step{
		{"POST", "/signin", nil}, // filled in per address below
		{"POST", "/signin/code", wrong},
		{"POST", "/signin/code", wrong},
		{"POST", "/signin/code", wrong},
		{"POST", "/signin/code", wrong},
		{"POST", "/signin/code", wrong},
		{"POST", "/signin/code", wrong},
	}
	walk := func(email string) []string {
		b := e.browser()
		var out []string
		for i, st := range steps {
			form := st.form
			if i == 0 {
				form = url.Values{"email": {email}}
			}
			w := b.do(st.method, st.path, form)
			out = append(out, fmt.Sprintf("%d %v %s", w.Code, w.Header().Get("Set-Cookie") != "", strip.ReplaceAllString(w.Body.String(), "nonce")))
		}
		return out
	}
	// The known address's real code is never typed: "000000" is wrong for
	// all three unless the random code happens to be 000000, so re-roll.
	var known []string
	for {
		known = walk("ada@example.com")
		if code, _ := e.lastMail(); code != "000000" {
			break
		}
	}
	for _, other := range []string{"nobody@example.com", "bo@example.com"} {
		got := walk(other)
		for i := range known {
			if got[i] != known[i] {
				t.Fatalf("%s differs from a registered address at step %d (%s %s):\nknown: %s\nother: %s",
					other, i, steps[i].method, steps[i].path, known[i], got[i])
			}
		}
	}
	if n := len(e.mailer.Sent()); n < 1 {
		t.Fatal("no mail for the registered address")
	}
	for _, m := range e.mailer.Sent() {
		if m.To != "ada@example.com" {
			t.Fatalf("mail sent to %s", m.To)
		}
	}

	// Expiry looks the same too.
	kb, ub := e.browser(), e.browser()
	kb.start("ada@example.com")
	ub.start("nobody@example.com")
	e.advance(TTL + time.Second)
	k, u := kb.do("POST", "/signin/code", wrong), ub.do("POST", "/signin/code", wrong)
	if k.Code != u.Code || k.Body.String() != u.Body.String() {
		t.Fatalf("expired code differs: %d %s vs %d %s", k.Code, k.Body, u.Code, u.Body)
	}
}

func TestDecoysDoNotCountTowardsTheLimit(t *testing.T) {
	e := newEnv(t)
	for range 10 {
		e.browser().start("nobody@example.com")
	}
	e.browser().start("ada@example.com")
	if n := len(e.mailer.Sent()); n != 1 {
		t.Fatalf("mails = %d", n)
	}
}

func TestServerWideCap(t *testing.T) {
	e := newEnv(t)
	for i := range MaxSigninsPerHour {
		if _, err := e.st.CreateSignin(context.Background(), store.NewSignin{
			Email: "x@example.com", LinkHash: fmt.Sprint("l", i), CodeHash: "c", BrowserHash: "b", Decoy: true, TTL: TTL,
		}); err != nil {
			t.Fatal(err)
		}
	}
	k, u := e.browser().start("ada@example.com"), e.browser().start("nobody@example.com")
	if k.Code != http.StatusTooManyRequests || k.Body.String() != u.Body.String() || len(e.mailer.Sent()) != 0 {
		t.Fatalf("over the cap: %d, same body %v, mails %d", k.Code, k.Body.String() == u.Body.String(), len(e.mailer.Sent()))
	}
}

func TestNewestEmailWinsInTheSameTab(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.start("ada@example.com")
	first, _ := e.lastMail()
	token := b.cookies[browserCookie]
	b.start("ada@example.com")
	second, _ := e.lastMail()
	if b.cookies[browserCookie] != token {
		t.Fatal("asking again replaced the browser token")
	}
	if first == second {
		t.Skip("same random code twice")
	}
	if w := b.do("POST", "/signin/code", url.Values{"code": {first}}); w.Code != http.StatusOK {
		t.Fatalf("older code: %d", w.Code)
	}
	wantSession(t, b, b.do("POST", "/signin/code", url.Values{"code": {second}}))
}

func TestDisabledPersonGetsNoMail(t *testing.T) {
	e := newEnv(t)
	if _, err := e.st.DisablePerson(context.Background(), "ada"); err != nil {
		t.Fatal(err)
	}
	e.browser().start("ada@example.com")
	if len(e.mailer.Sent()) != 0 {
		t.Fatal("mail sent to a disabled person")
	}
}

// With mail disabled (NOMISO_MAIL_PROVIDER=disabled, or nothing set) a
// sign-in still gets a code, which reaches nobody: no page, cookie or log
// line carries it. Codes and links are checked as always, so nobody can sign
// in; a server without mail has no way around the code.
func TestDisabledMailCannotSignIn(t *testing.T) {
	e := newEnv(t)
	e.h.Mailer = mail.Disabled{}
	b := e.browser()
	var seen []string
	keep := func(w *httptest.ResponseRecorder) {
		seen = append(seen, w.Body.String(), fmt.Sprint(w.Header()))
	}
	keep(b.start("ada@example.com"))
	if !strings.Contains(e.logs.String(), mail.ErrNotConfigured.Error()) {
		t.Fatalf("log = %q, want the failed send", e.logs)
	}
	var codeHash string
	if err := e.st.DB.QueryRow(`SELECT code_hash FROM signins`).Scan(&codeHash); err != nil {
		t.Fatal(err)
	}
	wrong := "000000"
	if hash(wrong) == codeHash {
		wrong = "111111"
	}
	for range store.MaxCodeAttempts {
		keep(b.do("POST", "/signin/code", url.Values{"code": {wrong}}))
	}
	keep(b.do("POST", "/signin/code", url.Values{"code": {""}}))
	keep(b.do("GET", "/signin/link", nil))
	keep(b.do("GET", "/signin/link?t=x", nil))
	if _, ok := b.cookies[SessionCookie]; ok {
		t.Fatal("signed in with mail disabled")
	}
	for _, s := range append(seen, e.logs.String()) {
		for _, c := range codeRE.FindAllString(s, -1) {
			if hash(c) == codeHash {
				t.Fatalf("the code leaked: %q", s)
			}
		}
	}
}

func TestFiveWrongCodesKill(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.start("ada@example.com")
	code, _ := e.lastMail()
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	for i := 1; i <= 4; i++ {
		w := b.do("POST", "/signin/code", url.Values{"code": {wrong}})
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), fmt.Sprintf("%d tries left", 5-i)) {
			t.Fatalf("wrong code %d: status %d body %s", i, w.Code, w.Body)
		}
	}
	w := b.do("POST", "/signin/code", url.Values{"code": {wrong}})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Too many wrong codes") {
		t.Fatalf("fifth wrong code: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/signin/code", url.Values{"code": {code}}); w.Code != http.StatusBadRequest {
		t.Fatalf("right code after death: %d", w.Code)
	}
	if _, ok := b.cookies[SessionCookie]; ok {
		t.Fatal("session after a dead sign-in")
	}
}

func TestExpiry(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.start("ada@example.com")
	code, token := e.lastMail()
	e.advance(TTL + time.Second)
	if w := b.do("POST", "/signin/code", url.Values{"code": {code}}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "expired") {
		t.Fatalf("expired code: %d %s", w.Code, w.Body)
	}
	if w := b.do("GET", "/signin/link?t="+token, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("expired link: %d", w.Code)
	}
}

func TestHourlyEmailLimit(t *testing.T) {
	e := newEnv(t)
	for range MaxEmailsPerHour + 2 {
		e.browser().start("ada@example.com")
		e.advance(time.Minute)
	}
	if n := len(e.mailer.Sent()); n != MaxEmailsPerHour {
		t.Fatalf("mails in an hour = %d, want %d", n, MaxEmailsPerHour)
	}
	e.advance(time.Hour)
	e.browser().start("ada@example.com")
	if n := len(e.mailer.Sent()); n != MaxEmailsPerHour+1 {
		t.Fatalf("after an hour: %d mails", n)
	}
}

func TestLinkInSameBrowser(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.start("ada@example.com")
	_, token := e.lastMail()
	wantSession(t, b, b.do("GET", "/signin/link?t="+token, nil))
	if w := b.do("GET", "/signin/link?t="+token, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("second use of link: %d", w.Code)
	}
}

func TestLinkInOtherBrowserIsRefused(t *testing.T) {
	e := newEnv(t)
	first, phone, scanner := e.browser(), e.browser(), e.browser()
	first.start("ada@example.com")
	code, token := e.lastMail()

	phone.start("bo@example.com") // the phone has its own, unrelated browser token
	for _, b := range []*browser{phone, scanner} {
		w := b.do("GET", "/signin/link?t="+token, nil)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "only works in the browser where you asked") {
			t.Fatalf("other browser: %d %s", w.Code, w.Body)
		}
		if _, ok := b.cookies[SessionCookie]; ok {
			t.Fatal("another browser got a session")
		}
	}
	// Nothing was spent: the first tab can still use the code, or the link.
	wantSession(t, first, first.do("POST", "/signin/code", url.Values{"code": {code}}))
}

func TestDailyWrongCodeCap(t *testing.T) {
	e := newEnv(t)
	wrongFor := func(code string) string {
		if code == "000000" {
			return "111111"
		}
		return "000000"
	}
	// Two sign-ins, five wrong codes each: ten wrong codes today.
	for range 2 {
		b := e.browser()
		b.start("ada@example.com")
		code, _ := e.lastMail()
		for range store.MaxCodeAttempts {
			b.do("POST", "/signin/code", url.Values{"code": {wrongFor(code)}})
		}
		e.advance(31 * time.Minute)
	}
	sent := len(e.mailer.Sent())
	b := e.browser()
	b.start("ada@example.com")
	if len(e.mailer.Sent()) != sent {
		t.Fatal("email sent after ten wrong codes today")
	}

	// An unknown address hits the same wall at the same point.
	k, u := e.browser(), e.browser()
	k.start("ada@example.com")
	u.start("nobody@example.com")
	for range store.MaxCodeAttempts {
		u.do("POST", "/signin/code", url.Values{"code": {"000000"}})
	}
	u2 := e.browser()
	u2.start("nobody@example.com")
	for range store.MaxCodeAttempts {
		u2.do("POST", "/signin/code", url.Values{"code": {"000000"}})
	}
	u3 := e.browser()
	u3.start("nobody@example.com")
	kw, uw := k.do("POST", "/signin/code", url.Values{"code": {"000000"}}), u3.do("POST", "/signin/code", url.Values{"code": {"000000"}})
	if kw.Code != uw.Code || kw.Body.String() != uw.Body.String() || !strings.Contains(kw.Body.String(), "Too many wrong codes") {
		t.Fatalf("capped answers differ or are wrong:\n%d %s\n%d %s", kw.Code, kw.Body, uw.Code, uw.Body)
	}

	// A day later, mail flows again and a code works.
	e.advance(24 * time.Hour)
	b = e.browser()
	b.start("ada@example.com")
	if len(e.mailer.Sent()) != sent+1 {
		t.Fatal("no email a day later")
	}
	code, _ := e.lastMail()
	wantSession(t, b, b.do("POST", "/signin/code", url.Values{"code": {code}}))
}

func TestNoLinkOrCodeInLogs(t *testing.T) {
	e := newEnv(t)
	e.mailer.Err = errors.New("resend down")
	b := e.browser()
	b.start("ada@example.com")
	e.mailer.Err = nil
	b2 := e.browser()
	b2.start("ada@example.com")
	code, token := e.lastMail()
	b2.do("POST", "/signin/code", url.Values{"code": {"999999"}})
	b2.do("POST", "/signin/code", url.Values{"code": {code}})

	logs := e.logs.String()
	if !strings.Contains(logs, "resend down") {
		t.Fatalf("expected the send failure in the log, got %q", logs)
	}
	if strings.Contains(logs, code) || strings.Contains(logs, token) || strings.Contains(logs, b.cookies[browserCookie]) {
		t.Fatalf("log leaks a secret: %q", logs)
	}
	var stored int
	e.st.DB.QueryRow(`SELECT COUNT(*) FROM signins WHERE code_hash = ? OR link_hash = ?`, code, token).Scan(&stored)
	if stored != 0 {
		t.Fatal("plain code or link stored")
	}
}

func TestCrossOriginPostRefused(t *testing.T) {
	e := newEnv(t)
	r := httptest.NewRequest("POST", publicURL+"/signin", strings.NewReader("email=ada%40example.com"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "https://evil.example.net")
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	e.h.Wait()
	if w.Code != http.StatusForbidden || len(e.mailer.Sent()) != 0 {
		t.Fatalf("cross-origin post: %d, mails %d", w.Code, len(e.mailer.Sent()))
	}
}

func TestOAuthRequestIsHandedBack(t *testing.T) {
	e := newEnv(t)
	var gotRaw string
	var gotPerson store.Person
	e.h.Describe = func(raw string) (string, error) {
		if raw != `{"client":"claude"}` {
			return "", errors.New("bad request")
		}
		return "Claude", nil
	}
	e.h.Complete = func(w http.ResponseWriter, r *http.Request, p store.Person, raw string) {
		gotRaw, gotPerson = raw, p
		w.WriteHeader(http.StatusFound)
	}
	b := e.browser()

	// A tampered request is refused before any mail goes out.
	if w := b.do("POST", "/signin", url.Values{"email": {"ada@example.com"}, "oauth_request": {`{"client":"evil"}`}}); w.Code != http.StatusBadRequest {
		t.Fatalf("tampered request: %d", w.Code)
	}
	if len(e.mailer.Sent()) != 0 {
		t.Fatal("mail sent for a refused request")
	}

	w := b.do("POST", "/signin", url.Values{"email": {"ada@example.com"}, "oauth_request": {`{"client":"claude"}`}})
	if !strings.Contains(w.Body.String(), "<strong>Claude</strong> wants to connect") {
		t.Fatalf("wait page does not name the client: %s", w.Body)
	}
	code, _ := e.lastMail()
	b.do("POST", "/signin/code", url.Values{"code": {code}})
	if gotRaw != `{"client":"claude"}` || gotPerson.Name != "ada" {
		t.Fatalf("Complete got %q for %+v", gotRaw, gotPerson)
	}
	if _, ok := b.cookies[SessionCookie]; ok {
		t.Fatal("OAuth sign-in also created a web session")
	}
}

func TestRandomCodeShape(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		c := randomCode()
		if len(c) != 6 || strings.Trim(c, "0123456789") != "" {
			t.Fatalf("code %q", c)
		}
		seen[c] = true
	}
	if len(seen) < 190 {
		t.Fatalf("only %d distinct codes in 200", len(seen))
	}
}

// A web sign-in never goes to Complete, even when OAuth is wired in.
func TestWebSigninIgnoresComplete(t *testing.T) {
	e := newEnv(t)
	e.h.Complete = func(w http.ResponseWriter, r *http.Request, p store.Person, raw string) {
		t.Fatalf("Complete called for a web sign-in (raw %q)", raw)
	}
	b := e.browser()
	b.start("ada@example.com")
	code, _ := e.lastMail()
	wantSession(t, b, b.do("POST", "/signin/code", url.Values{"code": {code}}))
}

// The page with the code form must allow the OAuth redirect that follows it.
func TestFormActionAllowsCallbacks(t *testing.T) {
	e := newEnv(t)
	if csp := e.browser().start("ada@example.com").Header().Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'self';") {
		t.Fatalf("default CSP = %q", csp)
	}
	e.h.FormAction = "https://claude.ai http://localhost:*"
	csp := e.browser().start("ada@example.com").Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "form-action 'self' https://claude.ai http://localhost:*;") {
		t.Fatalf("CSP = %q", csp)
	}
}

func TestSignOutRevokesTheSession(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.start("ada@example.com")
	code, _ := e.lastMail()
	wantSession(t, b, b.do("POST", "/signin/code", url.Values{"code": {code}}))
	tok := b.cookies[SessionCookie]

	r := httptest.NewRequest("POST", publicURL+"/signout", nil)
	r.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	if SessionToken(r) != tok {
		t.Fatal("SessionToken does not read the cookie")
	}
	w := httptest.NewRecorder()
	if err := e.h.SignOut(w, r); err != nil {
		t.Fatal(err)
	}
	var expired bool
	for _, c := range w.Result().Cookies() {
		expired = expired || (c.Name == SessionCookie && c.MaxAge < 0 && c.Value == "")
	}
	if !expired {
		t.Fatal("session cookie not expired")
	}
	// The token itself is revoked, not only the cookie dropped.
	if _, ok := e.h.SessionPerson(r); ok {
		t.Fatal("session still valid after sign-out")
	}
	// Signing out with no session is not an error.
	if err := e.h.SignOut(httptest.NewRecorder(), httptest.NewRequest("POST", publicURL+"/signout", nil)); err != nil {
		t.Fatal(err)
	}
}

func TestSameOriginRule(t *testing.T) {
	for name, tc := range map[string]struct {
		site, origin string
		want         bool
	}{
		// Chromium with Referrer-Policy: no-referrer, as the pages send it.
		"same-origin page, Origin null": {"same-origin", "null", true},
		"same-origin page":              {"same-origin", publicURL, true},
		"other site":                    {"cross-site", "https://evil.example.net", false},
		"other site, Origin forged":     {"cross-site", publicURL, false},
		"sibling subdomain":             {"same-site", "https://other.example.com", false},
		"typed or bookmarked":           {"none", "", false},
		"old browser, our Origin":       {"", publicURL, true},
		"old browser, Origin null":      {"", "null", false},
		"old browser, other Origin":     {"", "https://evil.example.net", false},
		"not a browser":                 {"", "", true},
	} {
		r := httptest.NewRequest("POST", publicURL+"/signin", nil)
		if tc.site != "" {
			r.Header.Set("Sec-Fetch-Site", tc.site)
		}
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		if got := SameOrigin(r, publicURL); got != tc.want {
			t.Errorf("%s: SameOrigin = %v, want %v", name, got, tc.want)
		}
	}
}

// The first deploy's bug: a real browser posted the email form with
// "Origin: null" (the page's no-referrer policy) and was refused.
func TestBrowserPostWithNullOriginSignsIn(t *testing.T) {
	e := newEnv(t)
	post := func(site string) int {
		r := httptest.NewRequest("POST", publicURL+"/signin", strings.NewReader("email=ada%40example.com"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "null")
		if site != "" {
			r.Header.Set("Sec-Fetch-Site", site)
		}
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		e.h.Wait()
		return w.Code
	}
	if code := post(""); code != http.StatusForbidden {
		t.Fatalf("Origin null without Sec-Fetch-Site: %d, want 403", code)
	}
	if code := post("same-origin"); code != http.StatusOK {
		t.Fatalf("same-origin browser post: %d, want 200", code)
	}
	if n := len(e.mailer.Sent()); n != 1 {
		t.Fatalf("mails sent = %d, want 1", n)
	}
}

// An invitation works for one first sign-in within store.InviteTTL. After
// that the sign-in, even with the right code, is refused with a message;
// one already used stays used up.
func TestInvitationSignIn(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if err := e.st.SetAdmin(ctx, 0, "ada", true); err != nil {
		t.Fatal(err)
	}
	ada, _ := e.st.PersonByName(ctx, "ada")
	signIn := func(email string) (*browser, *httptest.ResponseRecorder) {
		t.Helper()
		b := e.browser()
		b.start(email)
		code, _ := e.lastMail()
		if m, _ := e.mailer.Last(); m.To != email {
			t.Fatalf("code sent to %q, want %q", m.To, email)
		}
		return b, b.do("POST", "/signin/code", url.Values{"code": {code}})
	}
	if _, err := e.st.Invite(ctx, ada.ID, "bo", "bo@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Invite(ctx, ada.ID, "cy", "cy@example.com"); err != nil {
		t.Fatal(err)
	}
	b, w := signIn("bo@example.com")
	if w.Code != http.StatusSeeOther || b.cookies[SessionCookie] == "" {
		t.Fatalf("invited sign-in: %d %s", w.Code, w.Body)
	}
	if bo, _ := e.st.PersonByName(ctx, "bo"); bo.InviteExpires != "" {
		t.Fatalf("invitation not used up: %+v", bo)
	}

	e.advance(store.InviteTTL)
	b, w = signIn("cy@example.com")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "invitation to Nōmiso has expired") || b.cookies[SessionCookie] != "" {
		t.Fatalf("expired invitation: %d %v %s", w.Code, b.cookies, w.Body)
	}
	if n := countWebSessions(t, e.st, "cy"); n != 0 {
		t.Fatalf("expired invitee got %d sessions", n)
	}
	// bo's invitation was used, so its end does not matter.
	if b, w = signIn("bo@example.com"); w.Code != http.StatusSeeOther {
		t.Fatalf("bo after expiry: %d %s", w.Code, w.Body)
	}
	if _, err := e.st.Reinvite(ctx, ada.ID, "cy"); err != nil {
		t.Fatal(err)
	}
	if b, w = signIn("cy@example.com"); w.Code != http.StatusSeeOther || b.cookies[SessionCookie] == "" {
		t.Fatalf("after a new invitation: %d %s", w.Code, w.Body)
	}
}

func countWebSessions(t *testing.T, st *store.Store, name string) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM credentials c JOIN people p ON p.id = c.person_id WHERE p.name = ?`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// With nobody registered, the sign-in page says how to add the first admin.
func TestFirstRunHint(t *testing.T) {
	e := newEnv(t)
	hint := "nomisod admin bootstrap NAME EMAIL"
	if w := e.browser().do("GET", "/signin", nil); strings.Contains(w.Body.String(), hint) {
		t.Fatal("hint shown with people registered")
	}
	if _, err := e.st.DB.Exec(`DELETE FROM people`); err != nil {
		t.Fatal(err)
	}
	if w := e.browser().do("GET", "/signin", nil); w.Code != 200 || !strings.Contains(w.Body.String(), hint) {
		t.Fatalf("no hint on an empty installation: %d %s", w.Code, w.Body)
	}
}
