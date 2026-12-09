package jobs

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

const ms = time.Millisecond

func ts(t time.Time) string { return t.UTC().Format(store.TimeLayout) }

// seed inserts rows with chosen times straight into the tables.
type seed struct {
	e      *env
	person int64
	n      int
}

func newSeed(e *env) *seed {
	e.t.Helper()
	p, err := e.st.AddPerson(context.Background(), "ada", "ada@example.com")
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.st.DB.Exec(`INSERT INTO oauth_clients (client_id, redirect_uris, created) VALUES ('c', '[]', ?)`, ts(start)); err != nil {
		e.t.Fatal(err)
	}
	return &seed{e: e, person: p.ID}
}

func (s *seed) exec(q string, args ...any) int64 {
	s.e.t.Helper()
	res, err := s.e.st.DB.Exec(q, args...)
	if err != nil {
		s.e.t.Fatalf("%s: %v", q, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (s *seed) key() string { s.n++; return fmt.Sprintf("k%d", s.n) }

func (s *seed) capture(created time.Time, raw string) int64 {
	var r any
	if raw != "" {
		r = raw
	}
	return s.exec(`INSERT INTO captures (person_id, source, consent, idempotency_key, raw_text, created)
		VALUES (?, 'web-paste', 'explicit', ?, ?, ?)`, s.person, s.key(), r, ts(created))
}

func (s *seed) entry(status string, created time.Time) int64 {
	c := s.capture(created, "")
	title, body := "t", "b"
	if status == "withdrawn" {
		title, body = "", ""
	}
	return s.exec(`INSERT INTO entries (capture_id, author_id, kind, evidence, title, body, status, created)
		VALUES (?, ?, 'finding', 'observation', ?, ?, ?, ?)`, c, s.person, title, body, status, ts(created))
}

func (s *seed) credential(expires *time.Time, revoked bool, created time.Time) int64 {
	var exp any
	if expires != nil {
		exp = ts(*expires)
	}
	return s.exec(`INSERT INTO credentials (person_id, kind, token_hash, scope, expires, revoked, created)
		VALUES (?, 'oauth_refresh', ?, 'read', ?, ?, ?)`, s.person, s.key(), exp, revoked, ts(created))
}

func (e *env) exists(table string, id int64) bool {
	e.t.Helper()
	var n int
	if err := e.st.DB.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE rowid = ?`, id).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n == 1
}

func at(t time.Time) *time.Time { return &t }

// Every rule, with a row just outside its window (removed) and one just
// inside (kept). Windows are counted back from now; a row exactly at the
// cutoff is kept.
func TestRetentionRules(t *testing.T) {
	e := newEnv(t)
	now := start.Add(200 * 24 * time.Hour)
	e.clock.Set(now)
	s := newSeed(e)

	type check struct {
		name, table string
		id          int64
		kept        bool
	}
	var checks []check
	add := func(name, table string, id int64, kept bool) {
		checks = append(checks, check{name, table, id, kept})
	}

	// Raw pasted text: 24 hours. The capture row stays either way.
	rawOld := s.capture(now.Add(-RawTextKeep-ms), "old paste")
	rawNew := s.capture(now.Add(-RawTextKeep), "new paste")

	// Drafts: 14 days. Shared and withdrawn entries are never removed.
	add("old draft", "entries", s.entry("draft", now.Add(-DraftKeep-ms)), false)
	add("new draft", "entries", s.entry("draft", now.Add(-DraftKeep)), true)
	add("old shared entry", "entries", s.entry("shared", now.Add(-DraftKeep-time.Hour)), true)
	add("old withdrawn entry", "entries", s.entry("withdrawn", now.Add(-DraftKeep-time.Hour)), true)

	// Audit and LLM usage: 180 days.
	add("old audit", "audit", s.exec(`INSERT INTO audit (via, action, target, created) VALUES ('web', 'x', 'y', ?)`, ts(now.Add(-AuditKeep-ms))), false)
	add("new audit", "audit", s.exec(`INSERT INTO audit (via, action, target, created) VALUES ('web', 'x', 'y', ?)`, ts(now.Add(-AuditKeep))), true)
	add("old usage", "llm_usage", s.exec(`INSERT INTO llm_usage (job_kind, model, in_tokens, out_tokens, created) VALUES ('place', 'm', 1, 1, ?)`, ts(now.Add(-LLMUsageKeep-ms))), false)
	add("new usage", "llm_usage", s.exec(`INSERT INTO llm_usage (job_kind, model, in_tokens, out_tokens, created) VALUES ('place', 'm', 1, 1, ?)`, ts(now.Add(-LLMUsageKeep))), true)

	// Sign-ins: 25 hours from creation.
	signin := func(created time.Time) int64 {
		return s.exec(`INSERT INTO signins (email, link_hash, code_hash, expires, created) VALUES ('ada@example.com', ?, 'c', ?, ?)`,
			s.key(), ts(created.Add(10*time.Minute)), ts(created))
	}
	add("old signin", "signins", signin(now.Add(-SigninKeep-ms)), false)
	add("new signin", "signins", signin(now.Add(-SigninKeep)), true)

	// Credentials: a day after expiry, revoked or not. Revoked ones wait
	// for expiry; revoked ones with no expiry go 90 days after creation.
	add("expired credential", "credentials", s.credential(at(now.Add(-ExpiredKeep-ms)), false, now.Add(-40*24*time.Hour)), false)
	add("just expired credential", "credentials", s.credential(at(now.Add(-ExpiredKeep)), false, now.Add(-40*24*time.Hour)), true)
	add("revoked, expired", "credentials", s.credential(at(now.Add(-ExpiredKeep-ms)), true, now.Add(-40*24*time.Hour)), false)
	add("revoked, not yet expired", "credentials", s.credential(at(now.Add(time.Hour)), true, now.Add(-30*24*time.Hour)), true)
	add("revoked, no expiry, old", "credentials", s.credential(nil, true, now.Add(-RevokedKeep-ms)), false)
	add("revoked, no expiry, new", "credentials", s.credential(nil, true, now.Add(-RevokedKeep)), true)
	add("live, no expiry, old", "credentials", s.credential(nil, false, now.Add(-RevokedKeep-time.Hour)), true)

	// OAuth codes: a day after expiry.
	code := func(expires time.Time) int64 {
		return s.exec(`INSERT INTO oauth_codes (code_hash, client_id, person_id, code_challenge, redirect_uri, scope, resource, expires)
			VALUES (?, 'c', ?, 'x', 'https://example.com/cb', 'read', 'https://example.com/mcp', ?)`, s.key(), s.person, ts(expires))
	}
	add("expired code", "oauth_codes", code(now.Add(-ExpiredKeep-ms)), false)
	add("just expired code", "oauth_codes", code(now.Add(-ExpiredKeep)), true)

	c, err := RunRetention(context.Background(), e.st, now)
	if err != nil {
		t.Fatal(err)
	}
	want := RetentionCounts{RawText: 1, Drafts: 1, Audit: 1, LLMUsage: 1, Signins: 1, Credentials: 3, OAuthCodes: 1}
	if c != want {
		t.Fatalf("counts = %+v, want %+v", c, want)
	}
	for _, ch := range checks {
		if got := e.exists(ch.table, ch.id); got != ch.kept {
			t.Errorf("%s: kept = %v, want %v", ch.name, got, ch.kept)
		}
	}
	for id, wantRaw := range map[int64]bool{rawOld: false, rawNew: true} {
		var raw *string
		if err := e.st.DB.QueryRow(`SELECT raw_text FROM captures WHERE id = ?`, id).Scan(&raw); err != nil {
			t.Fatalf("capture %d gone: %v", id, err)
		}
		if (raw != nil) != wantRaw {
			t.Errorf("capture %d raw_text kept = %v, want %v", id, raw != nil, wantRaw)
		}
	}

	// One audit row per rule, by the server (no person), via 'job'.
	rows, err := e.st.DB.Query(`SELECT action, target FROM audit WHERE via = 'job' AND person_id IS NULL ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var a, tg string
		rows.Scan(&a, &tg)
		got = append(got, a+" "+strings.Fields(tg)[0])
	}
	rows.Close()
	wantAudit := []string{"retention.raw_text 1", "retention.drafts 1", "retention.audit 1", "retention.llm_usage 1",
		"retention.signins 1", "retention.credentials 3", "retention.oauth_codes 1"}
	if strings.Join(got, ", ") != strings.Join(wantAudit, ", ") {
		t.Fatalf("audit rows:\n got %v\nwant %v", got, wantAudit)
	}

	// A second run removes nothing and audits nothing.
	if c, err := RunRetention(context.Background(), e.st, now); err != nil || c != (RetentionCounts{}) {
		t.Fatalf("second run = %+v, %v", c, err)
	}
	var n int
	e.st.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE via = 'job'`).Scan(&n)
	if n != len(wantAudit) {
		t.Fatalf("job audit rows after a second run = %d, want %d", n, len(wantAudit))
	}
}

// The daily cap on wrong codes (PRD 9.1) reads sign-ins created in the last
// 24 hours. Retention must not delete them early.
func TestRetentionKeepsTheDailyWrongCodeCap(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.st.AddPerson(ctx, "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	n := 0
	newSignin := func() string {
		n++
		browser := fmt.Sprintf("browser-%d", n)
		if _, err := e.st.CreateSignin(ctx, store.NewSignin{Email: "ada@example.com", LinkHash: fmt.Sprintf("link-%d", n),
			CodeHash: "right", BrowserHash: browser, TTL: 10 * time.Minute}); err != nil {
			t.Fatal(err)
		}
		return browser
	}
	// Two sign-ins, five wrong codes each: the cap of ten is reached.
	for range 2 {
		b := newSignin()
		for range store.MaxCodeAttempts {
			if _, _, err := e.st.TryCode(ctx, b, "wrong"); err != nil {
				t.Fatal(err)
			}
		}
	}
	capped := func() bool {
		t.Helper()
		_, out, err := e.st.TryCode(ctx, newSignin(), "right")
		if err != nil {
			t.Fatal(err)
		}
		switch out {
		case store.SigninDead:
			return true
		case store.SigninComplete:
			return false
		}
		t.Fatalf("unexpected outcome %v", out)
		return false
	}
	if !capped() {
		t.Fatal("cap not reached after ten wrong codes")
	}

	// Just inside the day: retention runs, the cap still holds.
	e.clock.Set(start.Add(24*time.Hour - ms))
	if _, err := RunRetention(ctx, e.st, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if !capped() {
		t.Fatal("retention lifted the daily cap early")
	}
	if wrong, _ := e.st.WrongCodesSince(ctx, "ada@example.com", e.clock.Now().Add(-24*time.Hour)); wrong != store.MaxWrongCodesPerDay {
		t.Fatalf("wrong codes in the last day = %d, want %d", wrong, store.MaxWrongCodesPerDay)
	}

	// After the day the cap lifts by itself; after the grace the rows go.
	e.clock.Set(start.Add(24*time.Hour + ms))
	if capped() {
		t.Fatal("cap still in force after 24 hours")
	}
	e.clock.Set(start.Add(SigninKeep + ms))
	c, err := RunRetention(ctx, e.st, e.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	if c.Signins != 3 { // the two capped ones and the first probe
		t.Fatalf("signins removed = %d, want 3", c.Signins)
	}
}

// The whole path: the scheduler enqueues retention, a worker runs it.
func TestRetentionJobRunsFromTheScheduler(t *testing.T) {
	e := newEnv(t)
	s := newSeed(e)
	old := s.entry("draft", start.Add(-DraftKeep-time.Hour))
	keep := s.entry("draft", start.Add(-time.Hour))
	e.q.Handle(KindRetention, RetentionHandler(e.st, e.clock.Now, e.q.Logf))
	ids := e.schedule(e.scheduler(RetentionSchedule()))
	if len(ids) != 1 {
		t.Fatalf("scheduled %v", ids)
	}
	if !e.runOnce() {
		t.Fatal("retention job did not run")
	}
	if j := e.job(ids[0]); j.State != "done" {
		t.Fatalf("retention job = %+v", j)
	}
	if e.exists("entries", old) || !e.exists("entries", keep) {
		t.Fatal("retention job removed the wrong drafts")
	}
	if !strings.Contains(e.logs.String(), "retention: removed raw_text=0 drafts=1") {
		t.Fatalf("logs: %s", e.logs)
	}
}

// PRD 10.6: pasted text lives 24 hours at most. Worst case: it arrives just
// after a retention run. Scheduler and worker are driven minute by minute,
// as the real tick does, and the text must be gone by 24 hours.
func TestPastedTextNeverOutlives24Hours(t *testing.T) {
	e := newEnv(t)
	s := newSeed(e)
	e.q.Handle(KindRetention, RetentionHandler(e.st, e.clock.Now, nil))
	sched := e.scheduler(RetentionSchedule())
	step := func() {
		e.schedule(sched)
		for e.runOnce() {
		}
	}
	step() // the 12:00 run
	pasted := start.Add(time.Second)
	e.clock.Set(pasted)
	id := s.capture(pasted, "a pasted chat")
	cleared := time.Time{}
	for now := pasted; !now.After(pasted.Add(24 * time.Hour)); now = now.Add(time.Minute) {
		e.clock.Set(now)
		step()
		var raw *string
		if err := e.st.DB.QueryRow(`SELECT raw_text FROM captures WHERE id = ?`, id).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if raw == nil {
			cleared = now
			break
		}
	}
	if cleared.IsZero() {
		t.Fatal("pasted text still stored 24 hours after it arrived")
	}
	// Cleared at the first hourly run after the window: 22 h + under an hour.
	if age := cleared.Sub(pasted); age <= RawTextKeep || age > RawTextKeep+RetentionEvery+time.Minute {
		t.Fatalf("cleared after %v; want after %v, within the next run", age, RawTextKeep)
	}
}
