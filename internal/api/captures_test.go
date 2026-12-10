package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/oauth"
	"github.com/tushardhara/nomiso/internal/store"
)

type fixture struct {
	t       *testing.T
	st      *store.Store
	h       http.Handler
	ada     oauth.Grant
	bob     oauth.Grant
	logs    *bytes.Buffer
	nowText string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), store.WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &fixture{t: t, st: st, logs: &bytes.Buffer{}, nowText: now.Format(store.TimeLayout)}
	for _, name := range []string{"ada", "bob"} {
		p, err := st.AddPerson(context.Background(), name, name+"@example.com")
		if err != nil {
			t.Fatal(err)
		}
		g := oauth.Grant{Person: p, Kind: store.KindOAuthAccess, Scopes: []string{"read", "write"}}
		if name == "ada" {
			f.ada = g
		} else {
			f.bob = g
		}
	}
	f.h = New(Config{Store: st, Logf: func(format string, a ...any) { fmt.Fprintf(f.logs, format+"\n", a...) }})
	return f
}

// post sends body (a value to encode, or a string sent as is) as g.
func (f *fixture) post(g *oauth.Grant, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	var raw []byte
	if s, ok := body.(string); ok {
		raw = []byte(s)
	} else {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			f.t.Fatal(err)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/api/captures", bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	if g != nil {
		r = r.WithContext(oauth.WithGrant(r.Context(), *g))
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func (f *fixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.st.DB.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func decode(t *testing.T, w *httptest.ResponseRecorder) CaptureResponse {
	t.Helper()
	var out CaptureResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return out
}

func entry(title string) map[string]any {
	return map[string]any{"kind": "finding", "evidence": "tested", "title": title, "body": "p95 fell from 300 ms to 120 ms."}
}

func request(key string, entries ...map[string]any) map[string]any {
	return map[string]any{
		"source": "claude-code", "source_ref": "brain, claude-code session 5b1e", "conversation_key": "claude-code:5b1e",
		"idempotency_key": key, "entries": entries,
	}
}

const keyA = "0123456789abcdef0123456789abcdef"

// A hook capture is stored with standing consent, shared at once with
// shared_at set, so the whole team sees it (PRD 10.1, 10 Dec 2026).
func TestCaptureSharedWithStandingConsent(t *testing.T) {
	f := newFixture(t)
	w := f.post(&f.ada, request(keyA, entry("Cache cuts p95"), entry("Pool size 20 is enough")))
	if w.Code != http.StatusCreated || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	out := decode(t, w)
	if out.Author != "ada" || out.Repeated || len(out.Entries) != 2 || out.Entries[0].Status != store.StatusShared || out.Entries[0].Duplicate {
		t.Fatalf("got %+v", out)
	}
	var source, consent, ref, conv, key string
	if err := f.st.DB.QueryRow(`SELECT source, consent, source_ref, conversation_key, idempotency_key FROM captures WHERE id = ?`, out.CaptureID).
		Scan(&source, &consent, &ref, &conv, &key); err != nil {
		t.Fatal(err)
	}
	if source != "claude-code" || consent != store.ConsentStanding || ref != "brain, claude-code session 5b1e" || conv != "claude-code:5b1e" {
		t.Fatalf("capture: %s %s %q %q", source, consent, ref, conv)
	}
	if !strings.HasPrefix(key, "rest:") || strings.Contains(key, keyA) {
		t.Fatalf("stored key %q is not namespaced and hashed", key)
	}
	var sharedAt sql.NullString
	if err := f.st.DB.QueryRow(`SELECT shared_at FROM entries WHERE id = ?`, out.Entries[0].ID).Scan(&sharedAt); err != nil {
		t.Fatal(err)
	}
	if sharedAt.String != f.nowText {
		t.Fatalf("shared_at = %v, want %s", sharedAt, f.nowText)
	}
	// Bob finds it at once.
	hits, err := f.st.Search(context.Background(), store.SearchQuery{ReaderID: f.bob.Person.ID, Text: "cache", Limit: 5})
	if err != nil || len(hits) != 1 || hits[0].Author != "ada" {
		t.Fatalf("bob's search: %+v, %v", hits, err)
	}
	if n := f.count(`SELECT COUNT(*) FROM audit WHERE via = 'cli' AND action = 'capture.save'`); n != 1 {
		t.Fatalf("%d audit rows", n)
	}
}

func TestCaptureConsentBySourceAndShare(t *testing.T) {
	for _, c := range []struct {
		source, share, consent, status string
		shared                         bool
	}{
		{"codex", "", store.ConsentStanding, store.StatusShared, true},
		{"claude-code", "now", store.ConsentStanding, store.StatusShared, true},
		{"cli", "now", store.ConsentExplicit, store.StatusShared, true},
		{"codex", "draft", store.ConsentNone, store.StatusDraft, false},
	} {
		t.Run(c.source+"/"+c.share, func(t *testing.T) {
			f := newFixture(t)
			req := request(keyA, entry("Cache cuts p95"))
			req["source"], req["share"] = c.source, c.share
			w := f.post(&f.ada, req)
			if w.Code != http.StatusCreated {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			out := decode(t, w)
			var consent string
			var sharedAt sql.NullString
			if err := f.st.DB.QueryRow(`SELECT c.consent, e.shared_at FROM captures c JOIN entries e ON e.capture_id = c.id WHERE c.id = ?`, out.CaptureID).
				Scan(&consent, &sharedAt); err != nil {
				t.Fatal(err)
			}
			if consent != c.consent || out.Entries[0].Status != c.status || sharedAt.Valid != c.shared {
				t.Fatalf("consent %s, status %s, shared_at %v", consent, out.Entries[0].Status, sharedAt)
			}
		})
	}
}

// The author is the token's person; an "author" anywhere in the body is
// ignored, like any unknown field.
func TestCaptureIgnoresAuthor(t *testing.T) {
	f := newFixture(t)
	e := entry("Cache cuts p95")
	e["author"] = "bob"
	req := request(keyA, e)
	req["author"], req["person_id"] = "bob", f.bob.Person.ID
	w := f.post(&f.ada, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if n := f.count(`SELECT COUNT(*) FROM entries WHERE author_id = ?`, f.ada.Person.ID); n != 1 {
		t.Fatalf("ada has %d entries", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM entries WHERE author_id = ?`, f.bob.Person.ID); n != 0 {
		t.Fatalf("bob has %d entries", n)
	}
}

func TestCaptureScopeAndAuth(t *testing.T) {
	f := newFixture(t)
	readOnly := f.ada
	readOnly.Scopes = []string{"read"}
	w := f.post(&readOnly, request(keyA, entry("Cache cuts p95")))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Header().Get("WWW-Authenticate"), "insufficient_scope") {
		t.Fatalf("read token: status %d, %q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
	if w := f.post(nil, request(keyA, entry("Cache cuts p95"))); w.Code != http.StatusUnauthorized {
		t.Fatalf("no grant: status %d", w.Code)
	}
	if n := f.count(`SELECT COUNT(*) FROM entries`); n != 0 {
		t.Fatalf("%d entries stored", n)
	}
	// Only POST.
	r := httptest.NewRequest(http.MethodGet, "/api/captures", nil)
	r = r.WithContext(oauth.WithGrant(r.Context(), f.ada))
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, r)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: status %d", rec.Code)
	}
}

func TestCaptureValidation(t *testing.T) {
	many := make([]map[string]any, 11)
	for i := range many {
		many[i] = entry(fmt.Sprintf("Finding %d", i))
	}
	for name, c := range map[string]struct {
		mut  func(map[string]any)
		want string
	}{
		"eleven entries": {func(r map[string]any) { r["entries"] = many }, "1 to 10"},
		"no entries":     {func(r map[string]any) { r["entries"] = []any{} }, "1 to 10"},
		"bad kind":       {func(r map[string]any) { r["entries"].([]map[string]any)[0]["kind"] = "rumour" }, "entry 1: kind"},
		"empty body":     {func(r map[string]any) { r["entries"].([]map[string]any)[0]["body"] = " " }, "body is empty"},
		"long title": {func(r map[string]any) {
			r["entries"].([]map[string]any)[0]["title"] = strings.Repeat("t", 141)
		}, "title is longer"},
		"chat source": {func(r map[string]any) { r["source"] = "chatgpt" }, "source must be"},
		"no source":   {func(r map[string]any) { delete(r, "source") }, "source must be"},
		"bad share":   {func(r map[string]any) { r["share"] = "later" }, "share must be"},
		"no key":      {func(r map[string]any) { delete(r, "idempotency_key") }, "idempotency_key"},
		"short key":   {func(r map[string]any) { r["idempotency_key"] = "abc" }, "idempotency_key"},
		"odd key":     {func(r map[string]any) { r["idempotency_key"] = keyA + " /" }, "idempotency_key"},
		"long conv":   {func(r map[string]any) { r["conversation_key"] = strings.Repeat("c", 129) }, "conversation_key"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			req := request(keyA, entry("Cache cuts p95"))
			c.mut(req)
			w := f.post(&f.ada, req)
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), c.want) {
				t.Fatalf("status %d, body %s; want 400 with %q", w.Code, w.Body, c.want)
			}
			if n := f.count(`SELECT COUNT(*) FROM captures`); n != 0 {
				t.Fatalf("%d captures stored", n)
			}
		})
	}
	f := newFixture(t)
	if w := f.post(&f.ada, "not json"); w.Code != http.StatusBadRequest {
		t.Fatalf("not json: status %d", w.Code)
	}
	if w := f.post(&f.ada, `{"source":"cli","entries":[{"body":"`+strings.Repeat("x", maxCaptureBytes)+`"}]}`); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too big: status %d", w.Code)
	}
}

// A credential refuses the whole request, naming its kind and never the
// text, in the answer and in the log.
func TestCaptureRefusesCredentials(t *testing.T) {
	key := "gh" + "p_" + strings.Repeat("aB3dE6", 6)
	for name, mut := range map[string]func(map[string]any){
		"detail":     func(r map[string]any) { r["entries"].([]map[string]any)[0]["detail"] = "export GH_TOKEN=" + key },
		"source_ref": func(r map[string]any) { r["source_ref"] = "repo " + key },
		"conv key":   func(r map[string]any) { r["conversation_key"] = key },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			req := request(keyA, entry("Cache cuts p95"))
			mut(req)
			w := f.post(&f.ada, req)
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "GitHub token") {
				t.Fatalf("status %d, body %s", w.Code, w.Body)
			}
			if strings.Contains(w.Body.String(), key) || strings.Contains(f.logs.String(), key) {
				t.Fatal("the credential was echoed")
			}
			if n := f.count(`SELECT COUNT(*) FROM entries`); n != 0 {
				t.Fatalf("%d entries stored", n)
			}
		})
	}
}

// A repeated batch (a retry after a timeout) returns the first result and
// stores nothing new (PRD 11.3).
func TestCaptureIdempotent(t *testing.T) {
	f := newFixture(t)
	req := request(keyA, entry("Cache cuts p95"), entry("Pool size 20 is enough"))
	first := decode(t, f.post(&f.ada, req))
	w := f.post(&f.ada, req)
	if w.Code != http.StatusOK {
		t.Fatalf("repeat: status %d: %s", w.Code, w.Body)
	}
	again := decode(t, w)
	if !again.Repeated || again.CaptureID != first.CaptureID || again.Entries[0].ID != first.Entries[0].ID || again.Entries[1].ID != first.Entries[1].ID {
		t.Fatalf("first %+v, again %+v", first, again)
	}
	if n := f.count(`SELECT COUNT(*) FROM entries`); n != 2 {
		t.Fatalf("%d entries", n)
	}
	// The same client key from another person is a different request: keys
	// are per person, so bob learns nothing about ada's.
	w = f.post(&f.bob, req)
	if w.Code != http.StatusCreated || decode(t, w).Repeated {
		t.Fatalf("bob: status %d: %s", w.Code, w.Body)
	}
}

// A new batch from the same session that repeats an entry's kind and title
// reports it as a duplicate instead of storing it again.
func TestCaptureConversationDuplicate(t *testing.T) {
	f := newFixture(t)
	first := decode(t, f.post(&f.ada, request(keyA, entry("Cache cuts p95"))))
	w := f.post(&f.ada, request("fedcba9876543210fedcba9876543210", entry("cache cuts P95!"), entry("New thing")))
	if w.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	out := decode(t, w)
	if !out.Entries[0].Duplicate || out.Entries[0].ID != first.Entries[0].ID || out.Entries[1].Duplicate {
		t.Fatalf("got %+v", out.Entries)
	}
	if n := f.count(`SELECT COUNT(*) FROM entries`); n != 2 {
		t.Fatalf("%d entries", n)
	}
}

// An entry withdrawn from a session stays withdrawn: sent again in a new
// batch, or the first batch repeated, it is reported as withdrawn and
// never stored again (tombstones, store migration 0006).
func TestCaptureWithdrawnStaysWithdrawn(t *testing.T) {
	f := newFixture(t)
	req := request(keyA, entry("Cache cuts p95"))
	first := decode(t, f.post(&f.ada, req))
	if _, err := f.st.WithdrawEntry(context.Background(), f.ada.Person.ID, first.Entries[0].ID, "mcp"); err != nil {
		t.Fatal(err)
	}
	w := f.post(&f.ada, request("fedcba9876543210fedcba9876543210", entry("cache cuts P95")))
	if w.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	got := decode(t, w).Entries[0]
	if !got.Withdrawn || !got.Duplicate || got.Status != store.StatusWithdrawn || got.Title != "" || got.ID != first.Entries[0].ID {
		t.Fatalf("got %+v", got)
	}
	again := decode(t, f.post(&f.ada, req))
	if !again.Repeated || !again.Entries[0].Withdrawn {
		t.Fatalf("repeat after withdrawal: %+v", again)
	}
	if n := f.count(`SELECT COUNT(*) FROM entries`); n != 1 {
		t.Fatalf("%d entries", n)
	}
	if strings.Contains(w.Body.String(), `"shared_now"`) {
		t.Fatalf("shared_now set: %s", w.Body)
	}
}

// A session's draft (a --review repo) sent again with share now is shared,
// and reported as shared_now.
func TestCaptureSharesOwnDraft(t *testing.T) {
	f := newFixture(t)
	req := request(keyA, entry("Cache cuts p95"))
	req["share"] = "draft"
	first := decode(t, f.post(&f.ada, req))
	if first.Entries[0].Status != store.StatusDraft {
		t.Fatalf("first %+v", first)
	}
	got := decode(t, f.post(&f.ada, request("fedcba9876543210fedcba9876543210", entry("Cache cuts p95")))).Entries[0]
	if !got.SharedNow || !got.Duplicate || got.Withdrawn || got.Status != store.StatusShared || got.ID != first.Entries[0].ID {
		t.Fatalf("got %+v", got)
	}
	var sharedAt sql.NullString
	if err := f.st.DB.QueryRow(`SELECT shared_at FROM entries WHERE id = ?`, got.ID).Scan(&sharedAt); err != nil || sharedAt.String != f.nowText {
		t.Fatalf("shared_at %v, %v", sharedAt, err)
	}
}

// A shared hook capture goes through SaveCapture's entryShared, like every
// way of sharing, so each entry is queued for job place, with its thread
// hint; a draft is not queued.
func TestCaptureQueuesPlace(t *testing.T) {
	f := newFixture(t)
	e := entry("Cache cuts p95")
	e["thread_hint"] = "Latency work"
	out := decode(t, f.post(&f.ada, request(keyA, e, entry("Pool size 20 is enough"))))
	var payloads []string
	rows, err := f.st.DB.Query(`SELECT payload FROM jobs WHERE kind = ? ORDER BY id`, store.PlaceJobKind)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		payloads = append(payloads, p)
	}
	rows.Close()
	if len(payloads) != 2 {
		t.Fatalf("%d place jobs: %v", len(payloads), payloads)
	}
	var first struct {
		EntryID    int64  `json:"entry_id"`
		ThreadHint string `json:"thread_hint"`
	}
	if err := json.Unmarshal([]byte(payloads[0]), &first); err != nil {
		t.Fatal(err)
	}
	if first.EntryID != out.Entries[0].ID || first.ThreadHint != "Latency work" {
		t.Fatalf("first place job %s, entry %d", payloads[0], out.Entries[0].ID)
	}
	// The hint is not stored on the entry.
	if n := f.count(`SELECT COUNT(*) FROM entries WHERE title LIKE '%Latency%' OR body LIKE '%Latency%'`); n != 0 {
		t.Fatalf("hint stored in %d entries", n)
	}
	g := newFixture(t)
	req := request(keyA, entry("Cache cuts p95"))
	req["share"] = "draft"
	g.post(&g.ada, req)
	if n := g.count(`SELECT COUNT(*) FROM jobs WHERE kind = ?`, store.PlaceJobKind); n != 0 {
		t.Fatalf("a draft queued %d place jobs", n)
	}
	// A credential in the hint refuses the batch, by kind only.
	key := "gh" + "p_" + strings.Repeat("aB3dE6", 6)
	bad := entry("Cache cuts p95")
	bad["thread_hint"] = key
	w := g.post(&g.ada, request("fedcba9876543210fedcba9876543210", bad))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "GitHub token") || strings.Contains(w.Body.String(), key) {
		t.Fatalf("status %d, body %s", w.Code, w.Body)
	}
}
