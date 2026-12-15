package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/extract"
	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/org"
	"github.com/tushardhara/nomiso/internal/signin"
	"github.com/tushardhara/nomiso/internal/store"
)

const publicURL = "https://nomiso.example.com"

// countingLLM counts calls and keeps the last request, around another LLM.
type countingLLM struct {
	mu   sync.Mutex
	n    int
	last llm.Request
	next llm.LLM
}

func (c *countingLLM) Complete(ctx context.Context, req llm.Request) (json.RawMessage, llm.Usage, error) {
	c.mu.Lock()
	c.n++
	c.last = req
	c.mu.Unlock()
	return c.next.Complete(ctx, req)
}

func (c *countingLLM) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

// blockingLLM waits until the request's context ends.
type blockingLLM struct{}

func (blockingLLM) Complete(ctx context.Context, _ llm.Request) (json.RawMessage, llm.Usage, error) {
	<-ctx.Done()
	return nil, llm.Usage{}, ctx.Err()
}

type env struct {
	t        *testing.T
	st       *store.Store
	llm      *countingLLM
	mux      *http.ServeMux
	ada, bo  store.Person
	mu       sync.Mutex
	logs     bytes.Buffer
	sessions *signin.Handler
}

func newEnv(t *testing.T, configure ...func(*Config)) *env {
	t.Helper()
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), store.WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &env{t: t, st: st}
	e.llm = &countingLLM{next: &llm.Fake{Dir: "testdata/recordings", Usage: st}}
	e.sessions = &signin.Handler{Store: st, PublicURL: publicURL}
	cfg := Config{Store: st, Sessions: e.sessions, PublicURL: publicURL, LLM: e.llm, CaptureMode: "ask", Now: func() time.Time { return now },
		Logf: func(f string, a ...any) { e.mu.Lock(); fmt.Fprintf(&e.logs, f+"\n", a...); e.mu.Unlock() }}
	for _, c := range configure {
		c(&cfg)
	}
	// Mounted the way internal/server mounts it, beside a stand-in sign-in page.
	e.mux = http.NewServeMux()
	h := New(cfg)
	for _, p := range Paths {
		e.mux.Handle(p, h)
	}
	e.mux.HandleFunc("/signin", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "sign-in page") })
	if e.ada, err = st.AddPerson(context.Background(), "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if e.bo, err = st.AddPerson(context.Background(), "bo", "bo@example.com"); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.st.DB.QueryRow(q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) logText() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.logs.String()
}

type browser struct {
	e      *env
	token  string // the web session cookie
	origin string // sent on POST; "" sends none
}

// signedIn gives p a web session the way signin.WebSession stores one.
func (e *env) signedIn(p store.Person) *browser {
	e.t.Helper()
	tok := fmt.Sprintf("test-session-%s-%d", p.Name, time.Now().UnixNano())
	sum := sha256.Sum256([]byte(tok))
	if _, err := e.st.CreateCredential(context.Background(), store.NewCredential{PersonID: p.ID, Kind: "web_session",
		TokenHash: hex.EncodeToString(sum[:]), Scope: "read write", TTL: time.Hour}); err != nil {
		e.t.Fatal(err)
	}
	return &browser{e: e, token: tok, origin: publicURL}
}

func (e *env) anonymous() *browser { return &browser{e: e, origin: publicURL} }

func (b *browser) do(method, target string, form url.Values) *httptest.ResponseRecorder {
	b.e.t.Helper()
	r := httptest.NewRequest(method, publicURL+target, strings.NewReader(form.Encode()))
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if b.origin != "" {
			r.Header.Set("Origin", b.origin)
		}
	}
	if b.token != "" {
		r.AddCookie(&http.Cookie{Name: signin.SessionCookie, Value: b.token})
	}
	w := httptest.NewRecorder()
	b.e.mux.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.Name == signin.SessionCookie && c.MaxAge < 0 {
			b.token = ""
		}
	}
	return w
}

var csrfRE = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// csrf reads the token from a page, as a browser form would carry it.
func (b *browser) csrf() string {
	b.e.t.Helper()
	w := b.do("GET", "/", nil)
	m := csrfRE.FindStringSubmatch(w.Body.String())
	if w.Code != http.StatusOK || m == nil {
		b.e.t.Fatalf("no CSRF token on My page: %d %s", w.Code, w.Body)
	}
	return m[1]
}

func (b *browser) post(target string, form url.Values) *httptest.ResponseRecorder {
	b.e.t.Helper()
	if form == nil {
		form = url.Values{}
	}
	if form.Get("csrf") == "" {
		form.Set("csrf", b.csrf())
	}
	return b.do("POST", target, form)
}

func chat(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "chats", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// proposals are what the preview shows for a chat: the recorded answer.
func proposals(t *testing.T, text string) []extract.Item {
	t.Helper()
	items, err := extract.Run(context.Background(), &llm.Fake{Dir: "testdata/recordings", Usage: nopUsage{}}, extract.Normalize(text), org.Org{})
	if err != nil {
		t.Fatal(err)
	}
	return items
}

type nopUsage struct{}

func (nopUsage) RecordLLMUsage(context.Context, string, string, int64, int64) error { return nil }

var captureRE = regexp.MustCompile(`name="capture" value="(\d+)"`)

func captureID(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	m := captureRE.FindStringSubmatch(w.Body.String())
	if m == nil {
		t.Fatalf("no capture id in the preview: %d %s", w.Code, w.Body)
	}
	return m[1]
}

// shareForm is the preview form as a browser sends it: every item's fields,
// and pick for the ticked ones.
func shareForm(capture string, items []extract.Item, picked ...int) url.Values {
	f := url.Values{"capture": {capture}}
	for i, it := range items {
		k := strconv.Itoa(i)
		f.Set("kind_"+k, it.Kind)
		f.Set("evidence_"+k, it.Evidence)
		f.Set("title_"+k, it.Title)
		f.Set("body_"+k, it.Body)
		f.Set("detail_"+k, it.Detail)
	}
	for _, i := range picked {
		f.Add("pick", strconv.Itoa(i))
	}
	return f
}

func TestPasteExtractPreviewShare(t *testing.T) {
	e := newEnv(t)
	ada := e.signedIn(e.ada)
	text := chat(t, "onboarding")
	items := proposals(t, text)
	if len(items) != 3 {
		t.Fatalf("recording has %d items", len(items))
	}

	if w := ada.do("GET", "/paste", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `<textarea class="chat"`) {
		t.Fatalf("paste form: %d %s", w.Code, w.Body)
	}
	// Browsers send a textarea with CRLF line endings.
	w := ada.post("/paste", url.Values{"chat": {strings.ReplaceAll(text, "\n", "\r\n")}})
	if w.Code != http.StatusOK {
		t.Fatalf("extract: %d %s", w.Code, w.Body)
	}
	body := w.Body.String()
	for _, it := range items {
		if !strings.Contains(body, html.EscapeString(it.Title)) {
			t.Errorf("preview does not list %q", it.Title)
		}
	}
	if strings.Contains(body, " checked>") {
		t.Error("an item is ticked before the person ticks it")
	}
	if e.llm.calls() != 1 {
		t.Fatalf("LLM calls = %d", e.llm.calls())
	}
	if e.llm.last.JobKind != llm.Extract || strings.Contains(e.llm.last.System, "tutorial") {
		t.Fatalf("request = %s, system prompt holds chat text: %v", e.llm.last.JobKind, strings.Contains(e.llm.last.System, "tutorial"))
	}
	// Nothing is an entry before Share, and the raw text is already gone.
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 0 {
		t.Fatalf("entries before share = %d", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM captures WHERE source = 'web-paste' AND consent = 'none' AND raw_text IS NULL AND person_id = ?`, e.ada.ID); n != 1 {
		t.Fatalf("pending paste rows with no raw text = %d", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM llm_usage WHERE job_kind = 'extract'`); n != 1 {
		t.Fatalf("llm_usage rows = %d", n)
	}

	// Tick the first and the third, editing the first's title.
	capture := captureID(t, w)
	form := shareForm(capture, items, 0, 2)
	form.Set("title_0", "Edited: skipping the tutorial lifted day-7 retention")
	form.Set("body_2", "Line one\r\nline two")
	w = ada.post("/paste/share", form)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Shared with the team now") {
		t.Fatalf("share: %d %s", w.Code, w.Body)
	}
	rows, err := e.st.DB.Query(`SELECT e.title, e.body, e.kind, e.author_id, e.status, e.shared_at IS NOT NULL, c.consent, c.raw_text IS NULL
		FROM entries e JOIN captures c ON c.id = e.capture_id ORDER BY e.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var title, body, kind, status, consent string
		var author int64
		var sharedAt, cleared bool
		if err := rows.Scan(&title, &body, &kind, &author, &status, &sharedAt, &consent, &cleared); err != nil {
			t.Fatal(err)
		}
		if author != e.ada.ID || status != "shared" || !sharedAt || consent != "explicit" || !cleared {
			t.Errorf("entry %q: author %d status %s shared_at %v consent %s raw text cleared %v", title, author, status, sharedAt, consent, cleared)
		}
		got = append(got, kind+": "+title+": "+body)
	}
	want := []string{
		"experiment: Edited: skipping the tutorial lifted day-7 retention: " + items[0].Body,
		"question: " + items[2].Title + ": Line one\nline two",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("stored:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// The same form again stores nothing new.
	w = ada.post("/paste/share", shareForm(capture, items, 0, 1, 2))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "already shared") {
		t.Fatalf("repeat: %d %s", w.Code, w.Body)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 2 {
		t.Fatalf("entries after repeat = %d", n)
	}
	// No chat text in the log.
	if logs := e.logText(); strings.Contains(logs, "tutorial") {
		t.Fatalf("log holds chat text: %s", logs)
	}
}

func TestPasteWithSecretIsRefusedBeforeTheModel(t *testing.T) {
	e := newEnv(t)
	ada := e.signedIn(e.ada)
	key := "ghp_" + strings.Repeat("Ab1", 12)
	text := "User: deploy is failing\nAssistant: set the token\nUser: it is " + key + "\n"
	w := ada.post("/paste", url.Values{"chat": {text}})
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d %s", w.Code, w.Body)
	}
	body := w.Body.String()
	if !strings.Contains(body, "GitHub token on line 3") || strings.Contains(body, key) {
		t.Fatalf("message should name the kind and line, not the key: %s", body)
	}
	if e.llm.calls() != 0 {
		t.Fatal("the model was called")
	}
	if n := e.count(`SELECT COUNT(*) FROM captures`); n != 0 {
		t.Fatalf("captures = %d", n)
	}
	// "risk-free" is not a key.
	if found := credentialLines("a risk-free rollout"); found != "" {
		t.Fatalf("risk-free flagged as %s", found)
	}
}

func TestPasteTooLong(t *testing.T) {
	e := newEnv(t)
	ada := e.signedIn(e.ada)
	w := ada.post("/paste", url.Values{"chat": {strings.Repeat("a", MaxPasteBytes+1)}})
	if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), "at most 200 KB") {
		t.Fatalf("over the text limit: %d %s", w.Code, w.Body)
	}
	// A body over the form limit is cut off before it is read.
	w = ada.post("/paste", url.Values{"chat": {strings.Repeat("é", pasteBodyLimit)}})
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("over the body limit: %d", w.Code)
	}
	if e.llm.calls() != 0 || e.count(`SELECT COUNT(*) FROM captures`) != 0 {
		t.Fatal("something was sent or stored")
	}
	if w := ada.post("/paste", url.Values{"chat": {" \r\n "}}); w.Code != http.StatusBadRequest {
		t.Fatalf("empty paste: %d", w.Code)
	}
}

// noUsage is a usage counter with nothing used today.
type noUsage struct{}

func (noUsage) LLMTokensSince(context.Context, time.Time) (map[string]int64, error) {
	return map[string]int64{}, nil
}

func TestPasteWithoutAnLLM(t *testing.T) {
	for name, m := range map[string]llm.LLM{"nil": nil, "disabled": llm.Disabled{},
		// nomisod puts the token caps in front of whatever LLM it chose.
		"disabled behind the caps": &llm.Capped{Next: llm.Disabled{}, Caps: llm.Caps{Daily: 1_000_000}, Usage: noUsage{}}} {
		e := newEnv(t, func(c *Config) { c.LLM = m })
		ada := e.signedIn(e.ada)
		w := ada.do("GET", "/paste", nil)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Extraction is not available") || strings.Contains(w.Body.String(), "<textarea") {
			t.Fatalf("%s: form: %d %s", name, w.Code, w.Body)
		}
		w = ada.post("/paste", url.Values{"chat": {chat(t, "onboarding")}})
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Extraction is not available") {
			t.Fatalf("%s: extract: %d %s", name, w.Code, w.Body)
		}
		if n := e.count(`SELECT COUNT(*) FROM captures`); n != 0 {
			t.Fatalf("%s: captures = %d", name, n)
		}
	}
	// A key but no model for extract: found out at call time; the capture
	// and its text are removed.
	e := newEnv(t, func(c *Config) {
		c.LLM = &llm.Claude{Config: llm.Config{APIKey: "test-key"}, Usage: nopUsage{}, BaseURL: "http://127.0.0.1:1"}
	})
	w := e.signedIn(e.ada).post("/paste", url.Values{"chat": {chat(t, "onboarding")}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "no language model is configured") {
		t.Fatalf("no model: %d %s", w.Code, w.Body)
	}
	if n := e.count(`SELECT COUNT(*) FROM captures`); n != 0 {
		t.Fatalf("captures = %d", n)
	}
}

// TestPasteAtTheTokenCap: extraction goes through the token caps (PRD 7.3),
// as nomisod wires it. A call the caps refuse never reaches the model; the
// page says the day's limit is reached and to try tomorrow, and the capture
// and its text are gone, as after any failed extraction.
func TestPasteAtTheTokenCap(t *testing.T) {
	for name, caps := range map[string]llm.Caps{
		"daily cap":          {Daily: 1},
		"extract's own cap":  {Daily: 10_000_000, Kind: map[llm.JobKind]int64{llm.Extract: 1}},
		"another kind's cap": {Daily: 10_000_000, Kind: map[llm.JobKind]int64{llm.Review: 1}},
	} {
		e := newEnv(t, func(c *Config) { c.LLM = &llm.Capped{Next: c.LLM, Caps: caps, Usage: c.Store} })
		ada := e.signedIn(e.ada)
		if w := ada.do("GET", "/paste", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `<textarea class="chat"`) {
			t.Fatalf("%s: a capped model is still available: %d %s", name, w.Code, w.Body)
		}
		w := ada.post("/paste", url.Values{"chat": {chat(t, "onboarding")}})
		body := w.Body.String()
		if name == "another kind's cap" {
			// Only extract's caps and the daily one apply to extraction.
			if w.Code != http.StatusOK || e.llm.calls() != 1 || !strings.Contains(body, `name="capture"`) {
				t.Fatalf("%s: %d, LLM calls %d: %s", name, w.Code, e.llm.calls(), body)
			}
			continue
		}
		if w.Code != notDone || !strings.Contains(body, "daily limit") || !strings.Contains(body, "Try again tomorrow") ||
			!strings.Contains(body, "nothing was stored") {
			t.Fatalf("%s: %d %s", name, w.Code, body)
		}
		if e.llm.calls() != 0 {
			t.Fatalf("%s: the model was called %d times past the cap", name, e.llm.calls())
		}
		if n := e.count(`SELECT COUNT(*) FROM captures`); n != 0 {
			t.Fatalf("%s: captures = %d", name, n)
		}
		if n := e.count(`SELECT COUNT(*) FROM llm_usage`); n != 0 {
			t.Fatalf("%s: llm_usage rows = %d", name, n)
		}
		if logs := e.logText(); !strings.Contains(logs, "token cap") || strings.Contains(logs, "tutorial") {
			t.Fatalf("%s: log: %s", name, logs)
		}
	}
}

func TestPasteNothingWorthSharing(t *testing.T) {
	e := newEnv(t)
	w := e.signedIn(e.ada).post("/paste", url.Values{"chat": {chat(t, "smalltalk")}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Nothing to share") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if n := e.count(`SELECT COUNT(*) FROM captures`); n != 0 {
		t.Fatalf("captures = %d", n)
	}
}

func TestPasteExtractionFails(t *testing.T) {
	e := newEnv(t)
	// No recording for this chat: the fake fails as a model call would.
	text := "User: a made-up chat with no recording about level 3 balance"
	w := e.signedIn(e.ada).post("/paste", url.Values{"chat": {text}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "nothing was stored") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if n := e.count(`SELECT COUNT(*) FROM captures`); n != 0 {
		t.Fatalf("captures = %d", n)
	}
	if logs := e.logText(); !strings.Contains(logs, "extraction for capture") || strings.Contains(logs, "level 3 balance") {
		t.Fatalf("log: %s", logs)
	}
}

func TestPasteTimeout(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.LLM = blockingLLM{}; c.ExtractTimeout = 20 * time.Millisecond })
	w := e.signedIn(e.ada).post("/paste", url.Values{"chat": {chat(t, "onboarding")}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "took too long") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if n := e.count(`SELECT COUNT(*) FROM captures`); n != 0 {
		t.Fatalf("captures = %d", n)
	}
}

// cancellingLLM ends the request itself, as a browser that goes away does,
// and then fails.
type cancellingLLM struct{ cancel context.CancelFunc }

func (c cancellingLLM) Complete(context.Context, llm.Request) (json.RawMessage, llm.Usage, error) {
	c.cancel()
	return nil, llm.Usage{}, context.Canceled
}

// TestCleanUpAfterTheRequestEnds: the raw text and the capture go even when
// the request's own context is over by the time extraction returns.
func TestCleanUpAfterTheRequestEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e := newEnv(t, func(c *Config) { c.LLM = cancellingLLM{cancel} })
	ada := e.signedIn(e.ada)
	form := url.Values{"chat": {chat(t, "onboarding")}, "csrf": {ada.csrf()}}
	r := httptest.NewRequest("POST", publicURL+"/paste", strings.NewReader(form.Encode())).WithContext(ctx)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: signin.SessionCookie, Value: ada.token})
	e.mux.ServeHTTP(httptest.NewRecorder(), r)
	if ctx.Err() == nil {
		t.Fatal("the request was not cancelled")
	}
	if n := e.count(`SELECT COUNT(*) FROM captures`); n != 0 {
		t.Fatalf("captures left after a cancelled request = %d", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM audit WHERE action = 'capture.discard'`); n != 1 {
		t.Fatalf("discard audit rows = %d", n)
	}
}

func TestLongTitleMustBeFixedBeforeSharing(t *testing.T) {
	e := newEnv(t)
	ada := e.signedIn(e.ada)
	text := chat(t, "export")
	items := proposals(t, text)
	w := ada.post("/paste", url.Values{"chat": {text}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Fix before sharing: title is longer than 140 characters") {
		t.Fatalf("preview: %d %s", w.Code, w.Body)
	}
	capture := captureID(t, w)
	w = ada.post("/paste/share", shareForm(capture, items, 0, 1))
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "Not shared: title is longer") {
		t.Fatalf("share unfixed: %d %s", w.Code, w.Body)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 0 {
		t.Fatalf("entries after a refused share = %d", n)
	}
	// The re-shown preview keeps the ticks.
	if strings.Count(w.Body.String(), " checked>") != 2 {
		t.Fatal("ticks lost")
	}
	form := shareForm(capture, items, 0, 1)
	form.Set("title_0", "Level editor export re-encodes every asset each time")
	if w := ada.post("/paste/share", form); w.Code != http.StatusOK {
		t.Fatalf("share fixed: %d %s", w.Code, w.Body)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries WHERE status = 'shared'`); n != 2 {
		t.Fatalf("entries = %d", n)
	}
}

func TestShareChecksEditedItems(t *testing.T) {
	e := newEnv(t)
	ada := e.signedIn(e.ada)
	text := chat(t, "onboarding")
	items := proposals(t, text)
	capture := captureID(t, ada.post("/paste", url.Values{"chat": {text}}))
	key := "AKIA" + strings.Repeat("Z", 16)
	for name, tc := range map[string]struct {
		edit func(url.Values)
		want string
	}{
		"key in detail": {func(f url.Values) { f.Set("detail_0", "creds: "+key) }, "Not shared: it looks like it contains a credential (AWS access key ID)"},
		"bad kind":      {func(f url.Values) { f.Set("kind_0", "rumour") }, "Not shared: kind &#34;rumour&#34; is not one of"},
		"empty body":    {func(f url.Values) { f.Set("body_0", " ") }, "Not shared: body is empty"},
	} {
		f := shareForm(capture, items, 0)
		tc.edit(f)
		w := ada.post("/paste/share", f)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := ada.post("/paste/share", shareForm(capture, items)); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "No item was ticked") {
		t.Fatalf("nothing ticked: %d %s", w.Code, w.Body)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 0 {
		t.Fatalf("entries = %d", n)
	}
}

func TestShareIntoAnotherPersonsPaste(t *testing.T) {
	e := newEnv(t)
	text := chat(t, "onboarding")
	items := proposals(t, text)
	capture := captureID(t, e.signedIn(e.ada).post("/paste", url.Values{"chat": {text}}))
	w := e.signedIn(e.bo).post("/paste/share", shareForm(capture, items, 0))
	if w.Code != http.StatusNotFound {
		t.Fatalf("bo shares into ada's paste: %d %s", w.Code, w.Body)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 0 {
		t.Fatalf("entries = %d", n)
	}
}

func TestPostChecks(t *testing.T) {
	e := newEnv(t)
	ada := e.signedIn(e.ada)
	bo := e.signedIn(e.bo)
	text := chat(t, "onboarding")
	good := ada.csrf()
	for name, tc := range map[string]struct {
		b      *browser
		origin string
		csrf   string
		code   int
	}{
		"no token":        {ada, publicURL, "", http.StatusForbidden},
		"wrong token":     {ada, publicURL, "not-the-token", http.StatusForbidden},
		"another session": {bo, publicURL, good, http.StatusForbidden},
		"cross-origin":    {ada, "https://evil.example.com", good, http.StatusForbidden},
		"no Origin":       {ada, "", good, http.StatusOK},
	} {
		b := *tc.b
		b.origin = tc.origin
		w := b.do("POST", "/paste", url.Values{"chat": {text}, "csrf": {tc.csrf}})
		if w.Code != tc.code {
			t.Errorf("%s: status %d, want %d", name, w.Code, tc.code)
		}
	}
	if e.llm.calls() != 1 {
		t.Fatalf("LLM calls = %d, want only the allowed one", e.llm.calls())
	}
	// Every POST route checks the token.
	for _, target := range []string{"/paste/share", "/entries/1/withdraw", "/entries/1/share", "/entries/share-all",
		"/links/1/confirm", "/links/1/dismiss", "/insights/1/useful", "/insights/1/not-useful", "/insights/1/dismiss", "/signout"} {
		if w := ada.do("POST", target, url.Values{"csrf": {"x"}}); w.Code != http.StatusForbidden {
			t.Errorf("%s without token: %d", target, w.Code)
		}
	}
	if ada.token == "" {
		t.Fatal("a refused sign-out signed out")
	}
}

func TestNotSignedIn(t *testing.T) {
	e := newEnv(t)
	anon := e.anonymous()
	for _, target := range []string{"/", "/paste", "/threads", "/threads/1", "/insights"} {
		w := anon.do("GET", target, nil)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/signin" {
			t.Errorf("GET %s: %d %q", target, w.Code, w.Header().Get("Location"))
		}
	}
	w := anon.do("POST", "/paste", url.Values{"chat": {chat(t, "onboarding")}, "csrf": {"x"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/signin" {
		t.Errorf("POST /paste: %d", w.Code)
	}
	// A revoked session is not signed in.
	ada := e.signedIn(e.ada)
	sum := sha256.Sum256([]byte(ada.token))
	if err := e.st.RevokeCredential(context.Background(), hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	if w := ada.do("GET", "/", nil); w.Code != http.StatusSeeOther {
		t.Errorf("revoked session: %d", w.Code)
	}
	if e.llm.calls() != 0 {
		t.Fatal("the model was called")
	}
	// Paths outside the pages are not served by them.
	if w := anon.do("GET", "/nope", nil); w.Code != http.StatusNotFound {
		t.Errorf("GET /nope: %d", w.Code)
	}
}

// seed saves entries the way sync_research does.
func (e *env) seed(p store.Person, key string, share bool, title string) int64 {
	e.t.Helper()
	consent := store.ConsentNone
	if share {
		consent = store.ConsentExplicit
	}
	res, err := e.st.SaveCapture(context.Background(), store.NewCapture{PersonID: p.ID, Via: "mcp", Source: "claude-chat",
		Consent: consent, Share: share, IdempotencyKey: key,
		Entries: []store.NewEntry{{Kind: "finding", Evidence: "observation", Title: title, Body: title + " body"}}})
	if err != nil {
		e.t.Fatal(err)
	}
	return res.Entries[0].ID
}

func TestMyPageShowsOnlyOwnEntries(t *testing.T) {
	e := newEnv(t)
	e.seed(e.ada, "a1", true, "Ada shared finding")
	e.seed(e.ada, "a2", false, "Ada draft finding")
	e.seed(e.bo, "b1", true, "Bo shared finding")
	e.seed(e.bo, "b2", false, "Bo draft finding")
	w := e.signedIn(e.ada).do("GET", "/", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	body := w.Body.String()
	for _, want := range []string{"Ada shared finding", "Ada draft finding", "Share all 1 drafts", "claude-chat: 10 Dec 2026 09:00", "Sign out (ada)"} {
		if !strings.Contains(body, want) {
			t.Errorf("My page lacks %q", want)
		}
	}
	for _, not := range []string{"Bo shared finding", "Bo draft finding"} {
		if strings.Contains(body, not) {
			t.Errorf("My page shows %q", not)
		}
	}
}

func TestWithdraw(t *testing.T) {
	e := newEnv(t)
	own := e.seed(e.ada, "a1", true, "Ada shared finding")
	other := e.seed(e.bo, "b1", true, "Bo shared finding")
	ada := e.signedIn(e.ada)

	w := ada.post(fmt.Sprintf("/entries/%d/withdraw", own), nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != fmt.Sprintf("/?done=withdrawn&n=%d", own) {
		t.Fatalf("withdraw own: %d %q", w.Code, w.Header().Get("Location"))
	}
	if n := e.count(`SELECT COUNT(*) FROM entries WHERE id = ? AND status = 'withdrawn' AND title = ''`, own); n != 1 {
		t.Fatal("own entry not withdrawn")
	}
	if n := e.count(`SELECT COUNT(*) FROM audit WHERE action = 'entry.withdraw' AND via = 'web' AND person_id = ?`, e.ada.ID); n != 1 {
		t.Fatalf("withdraw audit rows = %d", n)
	}
	page := ada.do("GET", w.Header().Get("Location"), nil).Body.String()
	if !strings.Contains(page, fmt.Sprintf("Entry #%d is withdrawn", own)) || strings.Contains(page, "Ada shared finding") {
		t.Fatalf("My page after withdrawal: %s", page)
	}

	w = ada.post(fmt.Sprintf("/entries/%d/withdraw", other), nil)
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "not one of your entries") {
		t.Fatalf("withdraw bo's: %d %s", w.Code, w.Body)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries WHERE id = ? AND status = 'shared' AND title = 'Bo shared finding'`, other); n != 1 {
		t.Fatal("bo's entry changed")
	}
	if w := ada.post("/entries/abc/withdraw", nil); w.Code != http.StatusNotFound {
		t.Fatalf("bad id: %d", w.Code)
	}
}

func TestShareDrafts(t *testing.T) {
	e := newEnv(t)
	d1 := e.seed(e.ada, "a1", false, "Ada draft one")
	e.seed(e.ada, "a2", false, "Ada draft two")
	boDraft := e.seed(e.bo, "b1", false, "Bo draft")
	ada := e.signedIn(e.ada)

	if w := ada.post(fmt.Sprintf("/entries/%d/share", boDraft), nil); w.Code != http.StatusNotFound {
		t.Fatalf("share bo's draft: %d", w.Code)
	}
	w := ada.post(fmt.Sprintf("/entries/%d/share", d1), nil)
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "done=shared") {
		t.Fatalf("share draft: %d %q", w.Code, w.Header().Get("Location"))
	}
	if n := e.count(`SELECT COUNT(*) FROM entries WHERE id = ? AND status = 'shared' AND shared_at IS NOT NULL`, d1); n != 1 {
		t.Fatal("draft not shared")
	}
	w = ada.post("/entries/share-all", nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/?done=shared-all&n=1" {
		t.Fatalf("share all: %d %q", w.Code, w.Header().Get("Location"))
	}
	if n := e.count(`SELECT COUNT(*) FROM entries WHERE status = 'draft'`); n != 1 {
		t.Fatalf("drafts left = %d (only bo's should be)", n)
	}
}

func TestSignOut(t *testing.T) {
	e := newEnv(t)
	ada := e.signedIn(e.ada)
	tok := ada.token
	w := ada.post("/signout", nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/signin" || ada.token != "" {
		t.Fatalf("sign out: %d %q, cookie kept %v", w.Code, w.Header().Get("Location"), ada.token != "")
	}
	// The old token no longer works even if a copy of the cookie is kept.
	ada.token = tok
	if w := ada.do("GET", "/", nil); w.Code != http.StatusSeeOther {
		t.Fatalf("old session after sign-out: %d", w.Code)
	}
}

func TestAboutIsPublic(t *testing.T) {
	e := newEnv(t)
	w := e.anonymous().do("GET", "/about", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	body := w.Body.String()
	for _, want := range []string{"Everything shared is visible to everyone on the team", "the shared research memory of your team", "Withdrawing", "Share this chat with Nōmiso? (yes / no)",
		`<code>ask</code> capture mode`, "Sign in"} {
		if !strings.Contains(body, html.EscapeString(want)) && !strings.Contains(body, want) {
			t.Errorf("About lacks %q", want)
		}
	}
	if w := e.signedIn(e.ada).do("GET", "/about", nil); !strings.Contains(w.Body.String(), "Sign out (ada)") {
		t.Error("About for a signed-in person has no sign-out")
	}
}

// TestAboutShowsPRDTable holds the About page to PRD 10.4, which says the
// table is shown there.
func TestAboutShowsPRDTable(t *testing.T) {
	prd, err := os.ReadFile(filepath.Join("..", "..", "docs", "PRD.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, sec, ok := strings.Cut(string(prd), "### 10.4 What is sent where")
	if !ok {
		t.Fatal("PRD 10.4 not found")
	}
	sec, _, _ = strings.Cut(sec, "###")
	var want []flow
	for _, line := range strings.Split(sec, "\n") {
		cells := strings.Split(strings.Trim(line, "| "), " | ")
		if !strings.HasPrefix(line, "| ") || len(cells) != 2 || cells[0] == "Data" {
			continue
		}
		want = append(want, flow{strings.ReplaceAll(cells[0], "`", ""), strings.ReplaceAll(cells[1], "`", "")})
	}
	if len(want) == 0 || fmt.Sprint(want) != fmt.Sprint(flows) {
		t.Fatalf("About's table differs from PRD 10.4:\nPRD:   %v\nAbout: %v", want, flows)
	}
	body := newEnv(t).anonymous().do("GET", "/about", nil).Body.String()
	for _, f := range flows {
		if !strings.Contains(body, html.EscapeString(f.Data)) || !strings.Contains(body, html.EscapeString(f.To)) {
			t.Errorf("About does not show %v", f)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	e := newEnv(t)
	for _, target := range []string{"/about", "/", "/paste"} {
		w := e.signedIn(e.ada).do("GET", target, nil)
		h := w.Header()
		if csp := h.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "form-action 'self'") ||
			strings.Contains(csp, "script-src") {
			t.Errorf("%s CSP = %q", target, csp)
		}
		if h.Get("Cache-Control") != "no-store" || h.Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s headers = %v", target, h)
		}
		if strings.Contains(w.Body.String(), "<script") {
			t.Errorf("%s has a script", target)
		}
	}
}
