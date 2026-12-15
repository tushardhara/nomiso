package jobs

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/store"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// e1 is 20:00 India time on 9 Dec 2026, the first digest due after start
// (17:30 India time). Each later one is a day on.
var e1 = time.Date(2026, 12, 9, 14, 30, 0, 0, time.UTC)

func day(n int) time.Time { return e1.Add(time.Duration(n) * 24 * time.Hour) }

// people seeds founders, their captures and entries with chosen times.
type people struct {
	e   *env
	ids map[string]int64
	n   int
}

func addPeople(e *env, names ...string) *people {
	e.t.Helper()
	p := &people{e: e, ids: map[string]int64{}}
	for _, name := range names {
		pr, err := e.st.AddPerson(context.Background(), name, name+"@example.com")
		if err != nil {
			e.t.Fatal(err)
		}
		p.ids[name] = pr.ID
	}
	return p
}

func (p *people) exec(q string, args ...any) int64 {
	p.e.t.Helper()
	res, err := p.e.st.DB.Exec(q, args...)
	if err != nil {
		p.e.t.Fatalf("%s: %v", q, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (p *people) capture(name, source, consent string, at time.Time, raw, ref string) int64 {
	p.e.t.Helper()
	p.n++
	var r, sr any
	if raw != "" {
		r = raw
	}
	if ref != "" {
		sr = ref
	}
	return p.exec(`INSERT INTO captures (person_id, source, source_ref, consent, idempotency_key, raw_text, created)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, p.ids[name], source, sr, consent, fmt.Sprintf("key-%d", p.n), r, ts(at))
}

// ent is one entry to seed. Its capture is made at created, from source
// (claude-chat if empty).
type ent struct {
	kind, evidence, status string // default finding, observation, shared
	title, body, detail    string
	source                 string
	created                time.Time
	shared                 *time.Time // shared_at; nil leaves it NULL
	confirmedBy            string
	resolved               bool
}

func (p *people) entry(name string, x ent) int64 {
	p.e.t.Helper()
	if x.kind == "" {
		x.kind = "finding"
	}
	if x.evidence == "" {
		x.evidence = "observation"
	}
	if x.status == "" {
		x.status = "shared"
	}
	if x.source == "" {
		x.source = "claude-chat"
	}
	if x.body == "" && x.status != "withdrawn" {
		x.body = "Why it matters."
	}
	var detail, shared, confirmed any
	if x.detail != "" {
		detail = x.detail
	}
	if x.shared != nil {
		shared = ts(*x.shared)
	}
	if x.confirmedBy != "" {
		confirmed = p.ids[x.confirmedBy]
	}
	// A draft is what an assistant saved unasked: consent none (PRD 10.1).
	consent := "explicit"
	if x.status == "draft" {
		consent = "none"
	}
	c := p.capture(name, x.source, consent, x.created, "", "")
	return p.exec(`INSERT INTO entries (capture_id, author_id, kind, evidence, title, body, detail, status,
		confirmed_by, resolved, created, shared_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c, p.ids[name], x.kind, x.evidence, x.title, x.body, detail, x.status, confirmed, x.resolved, ts(x.created), shared)
}

// share adds a shared finding created and shared at at.
func (p *people) share(name, title string, at time.Time) int64 {
	p.e.t.Helper()
	return p.entry(name, ent{title: title, created: at, shared: &at})
}

func (e *env) digester(m mail.Mailer) *Digester {
	return &Digester{Store: e.st, Mailer: m, Zone: kolkata(e.t), Now: e.clock.Now, Logf: e.q.Logf}
}

// startDigest registers the digest handler on the current Queue and returns
// a scheduler with the digest schedule, as nomisod does on start.
func (e *env) startDigest(m mail.Mailer) *Scheduler {
	e.q.Handle(KindDigest, e.digester(m).Handle)
	return e.scheduler(DigestSchedule(kolkata(e.t)))
}

func (e *env) digests() []store.Digest {
	e.t.Helper()
	rows, err := e.st.DB.Query(`SELECT period_end FROM digests WHERE kind = 'daily' ORDER BY period_end`)
	if err != nil {
		e.t.Fatal(err)
	}
	var ends []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		ends = append(ends, s)
	}
	rows.Close()
	var out []store.Digest
	for _, s := range ends {
		end, _ := time.Parse(store.TimeLayout, s)
		d, err := e.st.DigestByEnd(context.Background(), store.DigestDaily, end)
		if err != nil {
			e.t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

func (e *env) runDigest(d *Digester, end time.Time) DigestResult {
	e.t.Helper()
	res, err := d.Run(context.Background(), end)
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -update to create it)", err)
	}
	if got != string(want) {
		t.Fatalf("%s differs (go test -update rewrites it)\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

// resendLike stands in for Resend's idempotency: a repeat of a key with the
// same payload sends nothing; with a different payload it is refused
// (https://resend.com/docs/dashboard/emails/idempotency-keys). fail makes
// the next sends to an address fail.
type resendLike struct {
	mu        sync.Mutex
	fail      map[string]int
	attempts  []mail.Message
	byKey     map[string]mail.Message
	delivered []mail.Message
}

func (r *resendLike) Send(_ context.Context, m mail.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attempts = append(r.attempts, m)
	if r.fail[m.To] > 0 {
		r.fail[m.To]--
		return errors.New("mail: resend returned 500 (internal_server_error)")
	}
	if r.byKey == nil {
		r.byKey = map[string]mail.Message{}
	}
	if prev, ok := r.byKey[m.IdempotencyKey]; ok {
		if prev != m {
			return errors.New("mail: resend returned 409 (invalid_idempotent_request)")
		}
		return nil
	}
	r.byKey[m.IdempotencyKey] = m
	r.delivered = append(r.delivered, m)
	return nil
}

func recipients(ms []mail.Message) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.To)
	}
	return out
}

func TestDigestScheduleIs2000IndiaTime(t *testing.T) {
	loc := kolkata(t)
	sc := DigestSchedule(loc)
	if sc.Kind != KindDigest {
		t.Fatalf("kind = %q", sc.Kind)
	}
	for _, c := range []struct{ now, want time.Time }{
		{e1.Add(-ms), day(-1)},
		{e1, e1},
		{time.Date(2026, 12, 9, 23, 0, 0, 0, loc), e1}, // a start at 23:00 catches up 20:00
		{time.Date(2026, 12, 10, 19, 59, 0, 0, loc), e1},
	} {
		if got := sc.Last(c.now); !got.Equal(c.want) {
			t.Errorf("Last(%v) = %v, want %v", c.now, got, c.want)
		}
	}
	if got := e1.In(loc).Format("15:04"); got != "20:00" {
		t.Fatalf("e1 in India = %s", got)
	}
}

// One full day: what is listed, what is not, who gets it, and the text.
func TestDigestContentAndRecipients(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := addPeople(e, "ada", "bo", "cy", "dee", "eve", "fay")
	if _, err := e.st.DisablePerson(ctx, "dee"); err != nil {
		t.Fatal(err)
	}
	// fay is invited and has not signed in: no digest, no capture line.
	if _, err := e.st.DB.ExecContext(ctx, `UPDATE people SET invite_expires = '2027-01-01T00:00:00.000Z' WHERE name = 'fay'`); err != nil {
		t.Fatal(err)
	}
	end, start := e1, day(-1)
	at := func(d time.Duration) *time.Time { x := end.Add(d); return &x }

	want := []int64{
		p.entry("ada", ent{kind: "decision", title: "Store everything in one SQLite file",
			body: "One file, backed up by Litestream to R2. Nothing else to run.", created: *at(-2 * time.Hour), shared: at(-2 * time.Hour)}),
		p.entry("ada", ent{evidence: "tested", title: "FTS5 finds entries\nby title words",
			body: "Searched 60 seeded entries:\n\n\tevery title word matched. ‮The bm25 ranking put the\aright entry first in 23 of 25 questions, " +
				"and the two misses were questions written with words that appear in no entry at all. Details in the detail field, which the digest never shows.",
			detail: "DETAIL-ONLY-TEXT", created: *at(-5 * time.Hour), shared: at(-5 * time.Hour)}),
		// Exactly at the start of the period: in.
		p.entry("ada", ent{kind: "experiment", evidence: "external_claim", title: "Resend keeps idempotency keys a day",
			created: start, shared: &start}),
		p.entry("bo", ent{kind: "question", evidence: "ai_suggestion", title: "Should a quiet day still send a digest?",
			created: *at(-time.Hour), shared: at(-time.Hour)}),
		p.entry("bo", ent{kind: "decision", evidence: "tested", title: "Send the digest at 20:00 India time",
			confirmedBy: "ada", created: *at(-3 * time.Hour), shared: at(-3 * time.Hour)}),
		p.entry("bo", ent{kind: "question", title: "Which zone do we schedule in?", resolved: true,
			created: *at(-30 * time.Minute), shared: at(-30 * time.Minute)}),
		// A disabled person's shared entries stay, and are listed.
		p.entry("dee", ent{kind: "hypothesis", evidence: "ai_suggestion", title: "Founders read the digest on phones",
			created: *at(-4 * time.Hour), shared: at(-4 * time.Hour)}),
	}
	// Never listed: a draft (even one with shared_at set), a withdrawn entry,
	// one shared exactly at the end (next period) and one just before the start.
	p.entry("ada", ent{status: "draft", title: "DRAFT-TITLE", created: *at(-time.Hour), shared: at(-time.Hour)})
	withdrawn := p.entry("bo", ent{status: "withdrawn", created: *at(-time.Hour), shared: at(-time.Hour)})
	p.entry("ada", ent{title: "NEXT-PERIOD-TITLE", created: end, shared: &end})
	p.entry("ada", ent{title: "BEFORE-PERIOD-TITLE", created: start.Add(-ms), shared: at(-24*time.Hour - ms)})
	// Captures: raw text and source_ref never appear.
	p.capture("ada", "web-paste", "explicit", end.Add(-20*time.Minute), "PASTED-RAW-TEXT", "SOURCE-REF-TEXT")
	p.capture("ada", "claude-code", "explicit", end.Add(-10*time.Minute), "", "SOURCE-REF-TEXT")
	p.capture("cy", "claude-code", "explicit", end.Add(-72*time.Hour), "", "")
	p.capture("cy", "codex", "explicit", end.Add(30*time.Second), "", "") // after the period: not counted
	p.capture("dee", "claude-code", "explicit", end.Add(-time.Hour), "", "")
	// An unasked save: its time is not shown (ada's claude-code stays 19:50,
	// and the draft above adds no claude-chat time).
	p.capture("ada", "claude-code", "none", end.Add(-5*time.Minute), "", "")

	fake := &mail.Fake{}
	e.clock.Set(end.Add(time.Minute))
	d := e.digester(fake)
	res := e.runDigest(d, end)
	if !res.Created || res.Covered || res.Sent != 4 {
		t.Fatalf("result = %+v", res)
	}
	dg := res.Digest
	golden(t, "digest_day.golden", dg.BodyMD)

	slices.Sort(want)
	if !slices.Equal(dg.EntryIDs, want) {
		t.Fatalf("entry_ids = %v, want %v", dg.EntryIDs, want)
	}
	if slices.Contains(dg.EntryIDs, withdrawn) {
		t.Fatal("withdrawn entry listed")
	}
	if dg.PeriodStart != ts(start) || dg.PeriodEnd != ts(end) || dg.Synthesis != "template" ||
		dg.DeliveredAt != ts(e.clock.Now()) || dg.Corrected {
		t.Fatalf("digest = %+v", dg)
	}
	for _, bad := range []string{"@", "PASTED-RAW-TEXT", "SOURCE-REF-TEXT", "DETAIL-ONLY-TEXT", "DRAFT-TITLE",
		"NEXT-PERIOD-TITLE", "BEFORE-PERIOD-TITLE", "‮", "\a", "no activity"} {
		if strings.Contains(dg.BodyMD, bad) {
			t.Errorf("body contains %q", bad)
		}
	}

	// One message per enabled person, none to dee or fay; each with its own key.
	sent := fake.Sent()
	if got := recipients(sent); !slices.Equal(got, []string{"ada@example.com", "bo@example.com", "cy@example.com", "eve@example.com"}) {
		t.Fatalf("sent to %v", got)
	}
	keys := map[string]bool{}
	for _, m := range sent {
		if m.Subject != "Nōmiso digest, Wed 9 Dec 2026" || m.Text != dg.BodyMD || m.HTML != "" {
			t.Fatalf("message = %+v", m)
		}
		if m.IdempotencyKey != DigestKey("daily", ts(end), m.To) || len(m.IdempotencyKey) > 256 ||
			strings.Contains(m.IdempotencyKey, "@") {
			t.Fatalf("key = %q", m.IdempotencyKey)
		}
		keys[m.IdempotencyKey] = true
	}
	if len(keys) != len(sent) {
		t.Fatalf("keys not distinct: %v", keys)
	}
	if strings.Contains(e.logs.String(), "@") {
		t.Fatalf("an address reached the log: %s", e.logs)
	}
	var audits []string
	rows, _ := e.st.DB.Query(`SELECT action || ' ' || target FROM audit WHERE via = 'job' AND person_id IS NULL AND action LIKE 'digest.%' ORDER BY id`)
	for rows.Next() {
		var s string
		rows.Scan(&s)
		audits = append(audits, s)
	}
	rows.Close()
	wantAudit := []string{
		fmt.Sprintf("digest.create digest %d daily %s: 7 entries", dg.ID, ts(end)),
		fmt.Sprintf("digest.deliver digest %d: 4 recipients", dg.ID),
	}
	if !slices.Equal(audits, wantAudit) {
		t.Fatalf("audit = %q, want %q", audits, wantAudit)
	}

	// Running the same period again sends nothing.
	if res := e.runDigest(d, end); res.Created || res.Sent != 0 || res.Digest.ID != dg.ID {
		t.Fatalf("second run = %+v", res)
	}
	if n := len(fake.Sent()); n != 4 {
		t.Fatalf("messages after a second run = %d", n)
	}
}

// PRD 14 leaves quiet days open. The digest still goes out, says nothing was
// shared, and keeps the capture status.
func TestDigestEmptyDay(t *testing.T) {
	e := newEnv(t)
	p := addPeople(e, "ada", "bo")
	p.capture("ada", "codex", "explicit", e1.Add(-50*time.Hour), "", "")
	p.entry("ada", ent{status: "draft", title: "DRAFT-TITLE", created: e1.Add(-time.Hour)})
	fake := &mail.Fake{}
	e.clock.Set(e1.Add(time.Minute))
	res := e.runDigest(e.digester(fake), e1)
	golden(t, "digest_empty.golden", res.Digest.BodyMD)
	var raw string
	if err := e.st.DB.QueryRow(`SELECT entry_ids FROM digests WHERE id = ?`, res.Digest.ID).Scan(&raw); err != nil || raw != "[]" {
		t.Fatalf("entry_ids = %q, %v; want []", raw, err)
	}
	sent := fake.Sent()
	if len(sent) != 2 || sent[0].Subject != "Nōmiso digest, Wed 9 Dec 2026: nothing new" {
		t.Fatalf("sent = %+v", sent)
	}
	// ada's only capture in the period was an unasked save that made a
	// draft: it is not shown, so nothing hints that the draft exists.
	if !strings.Contains(res.Digest.BodyMD, "- ada: no captures received since 7 Dec 18:00; last per source: codex 7 Dec 18:00\n") ||
		strings.Contains(res.Digest.BodyMD, "claude-chat") {
		t.Fatalf("body:\n%s", res.Digest.BodyMD)
	}
}

// An entry shared exactly at a boundary is in exactly one digest, and an
// entry drafted in one period and shared in the next is in the second only.
func TestDigestPeriodBoundaries(t *testing.T) {
	e := newEnv(t)
	p := addPeople(e, "ada")
	d := e.digester(&mail.Fake{})
	e2 := day(1)
	first := p.share("ada", "at the first start", day(-1))
	p.share("ada", "just before the first start", day(-1).Add(-ms))
	lastOfDay1 := p.share("ada", "just before the first end", e1.Add(-ms))
	atEnd := p.share("ada", "exactly at the first end", e1)
	lastOfDay2 := p.share("ada", "just before the second end", e2.Add(-ms))
	p.share("ada", "exactly at the second end", e2)
	draft := p.entry("ada", ent{status: "draft", title: "drafted on day 1", created: e1.Add(-2 * time.Hour)})

	e.clock.Set(e1.Add(time.Minute))
	d1 := e.runDigest(d, e1).Digest
	// The draft is shared an hour into day 2.
	if _, err := e.st.DB.Exec(`UPDATE entries SET status = 'shared', shared_at = ? WHERE id = ?`, ts(e1.Add(time.Hour)), draft); err != nil {
		t.Fatal(err)
	}
	e.clock.Set(e2.Add(time.Minute))
	d2 := e.runDigest(d, e2).Digest

	if !slices.Equal(d1.EntryIDs, []int64{first, lastOfDay1}) {
		t.Errorf("day 1 entries = %v, want %v", d1.EntryIDs, []int64{first, lastOfDay1})
	}
	if !slices.Equal(d2.EntryIDs, []int64{atEnd, lastOfDay2, draft}) {
		t.Errorf("day 2 entries = %v, want %v", d2.EntryIDs, []int64{atEnd, lastOfDay2, draft})
	}
	if d1.PeriodStart != ts(day(-1)) || d1.PeriodEnd != ts(e1) || d2.PeriodStart != d1.PeriodEnd || d2.PeriodEnd != ts(e2) {
		t.Fatalf("periods: %s to %s, then %s to %s", d1.PeriodStart, d1.PeriodEnd, d2.PeriodStart, d2.PeriodEnd)
	}
}

// The server dies after the digests row is committed and before any mail
// goes out. On start the job is requeued, and the retry sends the stored
// digest once to each person.
func TestDigestCrashAfterInsertBeforeSend(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := addPeople(e, "ada", "bo", "cy")
	p.share("ada", "a finding", e1.Add(-time.Hour))
	fake := &mail.Fake{}
	e.clock.Set(e1.Add(30 * time.Second))
	ids := e.schedule(e.startDigest(fake))
	if len(ids) != 1 {
		t.Fatalf("scheduled %v", ids)
	}
	// What the worker did before the crash: claim the job, create the row.
	if _, err := e.st.ClaimJob(ctx, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if _, created, err := e.digester(fake).create(ctx, dailySpec, e1); err != nil || !created {
		t.Fatalf("create = %v, %v", created, err)
	}

	e.restart()
	e.clock.Advance(time.Minute)
	sched := e.startDigest(fake)
	if err := e.q.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if ids := e.schedule(sched); len(ids) != 0 {
		t.Fatalf("restart scheduled again: %v", ids)
	}
	if !e.runOnce() {
		t.Fatal("requeued digest job did not run")
	}
	if got := recipients(fake.Sent()); !slices.Equal(got, []string{"ada@example.com", "bo@example.com", "cy@example.com"}) {
		t.Fatalf("sent to %v", got)
	}
	if j := e.job(ids[0]); j.State != "done" || j.Attempts != 2 {
		t.Fatalf("job = %+v", j)
	}
	ds := e.digests()
	if len(ds) != 1 || ds[0].DeliveredAt == "" {
		t.Fatalf("digests = %+v", ds)
	}

	// Later ticks and another restart send nothing more.
	e.clock.Advance(time.Hour)
	e.restart()
	sched = e.startDigest(fake)
	if ids := e.schedule(sched); len(ids) != 0 || e.runOnce() {
		t.Fatalf("ran again after delivery: %v", ids)
	}
	if n := len(fake.Sent()); n != 3 {
		t.Fatalf("messages = %d, want 3", n)
	}
}

// One send fails; the retry sends the same message with the same key to
// everyone, so people who had it get nothing new and the one who did not
// gets it once.
func TestDigestRetryAfterPartialSend(t *testing.T) {
	e := newEnv(t)
	p := addPeople(e, "ada", "bo", "cy")
	p.share("bo", "a finding", e1.Add(-time.Hour))
	rs := &resendLike{fail: map[string]int{"bo@example.com": 1}}
	e.clock.Set(e1.Add(30 * time.Second))
	ids := e.schedule(e.startDigest(rs))
	if !e.runOnce() {
		t.Fatal("digest did not run")
	}
	j := e.job(ids[0])
	if j.State != "queued" || j.Attempts != 1 || !strings.Contains(j.LastError, "to bo:") || strings.Contains(j.LastError, "@") {
		t.Fatalf("after a failed send, job = %+v", j)
	}
	if ds := e.digests(); len(ds) != 1 || ds[0].DeliveredAt != "" {
		t.Fatalf("digest marked delivered with a send missing: %+v", ds)
	}

	e.clock.Advance(Backoff(1))
	if !e.runOnce() {
		t.Fatal("retry did not run")
	}
	if j := e.job(ids[0]); j.State != "done" {
		t.Fatalf("job = %+v", j)
	}
	if got := recipients(rs.delivered); !slices.Equal(got, []string{"ada@example.com", "cy@example.com", "bo@example.com"}) {
		t.Fatalf("delivered to %v, want each person once", got)
	}
	if len(rs.attempts) != 6 {
		t.Fatalf("attempts = %d, want 6 (3 per run)", len(rs.attempts))
	}
	for i := range 3 {
		if a, b := rs.attempts[i], rs.attempts[i+3]; a != b {
			t.Fatalf("retry changed the message:\n%+v\n%+v", a, b)
		}
	}
	if ds := e.digests(); len(ds) != 1 || ds[0].DeliveredAt != ts(e.clock.Now()) {
		t.Fatalf("digests = %+v", ds)
	}
}

// The M1 criterion in code: the server runs from 17:30 on 9 Dec to 20:05 on
// 10 Dec while people share, restarting around both 20:00 runs. Every period
// is sent once to each person, periods follow on with no gap, and every
// shared entry is in exactly one digest.
func TestDigestTwoDaysNoGapsNoDuplicates(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	names := []string{"ada", "bo", "cy"}
	p := addPeople(e, names...)
	fake := &mail.Fake{}
	sched := e.startDigest(fake)

	var shared []int64
	atBoundary := int64(0)
	stop := day(1).Add(5 * time.Minute)
	for now, i := start, 0; !now.After(stop); now, i = now.Add(5*time.Minute), i+1 {
		e.clock.Set(now)
		// Every 35 minutes, and once exactly at 20:00 on 9 Dec. Nothing is
		// shared after the last 20:00: the next digest would list it.
		if (i%7 == 3 || now.Equal(e1)) && now.Before(day(1)) {
			id := p.share(names[i%3], fmt.Sprintf("entry %d", i), now)
			shared = append(shared, id)
			if now.Equal(e1) {
				atBoundary = id
			}
		}
		e.schedule(sched)
		switch {
		case now.Equal(e1):
			// Crash after the job is queued, before it runs.
			e.restart()
			sched = e.startDigest(fake)
			if err := e.q.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			if ids := e.schedule(sched); len(ids) != 0 {
				t.Fatalf("restart at 20:00 scheduled again: %v", ids)
			}
		case now.Equal(day(1)):
			// Crash after the row is made, before any mail.
			if _, err := e.st.ClaimJob(ctx, now); err != nil {
				t.Fatal(err)
			}
			if _, _, err := e.digester(fake).create(ctx, dailySpec, now); err != nil {
				t.Fatal(err)
			}
			e.restart()
			sched = e.startDigest(fake)
			if err := e.q.Recover(ctx); err != nil {
				t.Fatal(err)
			}
		}
		for e.runOnce() {
		}
	}

	// The 8 Dec digest is caught up at start; then 9 and 10 Dec.
	ds := e.digests()
	if len(ds) != 3 {
		t.Fatalf("digests = %d, want 3", len(ds))
	}
	seen := map[int64]string{}
	for i, d := range ds {
		if d.PeriodEnd != ts(day(i-1)) || d.DeliveredAt == "" {
			t.Fatalf("digest %d = %+v", i, d)
		}
		if i == 0 && d.PeriodStart != ts(day(-2)) || i > 0 && d.PeriodStart != ds[i-1].PeriodEnd {
			t.Fatalf("digest %d starts %s", i, d.PeriodStart)
		}
		for _, id := range d.EntryIDs {
			if prev, dup := seen[id]; dup {
				t.Fatalf("entry %d in the digests ending %s and %s", id, prev, d.PeriodEnd)
			}
			seen[id] = d.PeriodEnd
		}
	}
	for _, id := range shared {
		if _, ok := seen[id]; !ok {
			t.Errorf("entry %d in no digest", id)
		}
	}
	if len(seen) != len(shared) {
		t.Fatalf("digests list %d entries, %d were shared", len(seen), len(shared))
	}
	if seen[atBoundary] != ts(day(1)) {
		t.Fatalf("entry shared at 20:00 on 9 Dec went in the digest ending %s", seen[atBoundary])
	}
	if len(ds[1].EntryIDs) == 0 || len(ds[2].EntryIDs) == 0 {
		t.Fatal("a day had no entries; the test shares too rarely")
	}

	// Each person got each digest once: three people, three digests.
	sent := fake.Sent()
	if len(sent) != 9 {
		t.Fatalf("messages = %d, want 9", len(sent))
	}
	keys := map[string]bool{}
	for _, m := range sent {
		if keys[m.IdempotencyKey] {
			t.Fatalf("sent twice: %s to %s", m.Subject, m.To)
		}
		keys[m.IdempotencyKey] = true
	}
	var n, done int
	e.st.DB.QueryRow(`SELECT COUNT(*), SUM(state = 'done') FROM jobs WHERE kind = ?`, KindDigest).Scan(&n, &done)
	if n != 3 || done != 3 {
		t.Fatalf("digest jobs = %d, done = %d", n, done)
	}
}

// Down over two 20:00s: on start only the last period is scheduled, and it
// covers everything since the last digest.
func TestDigestMissedDaysCaughtUp(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := addPeople(e, "ada", "bo")
	fake := &mail.Fake{}
	sched := e.startDigest(fake)
	e.clock.Set(e1.Add(time.Minute))
	e.schedule(sched) // 9 Dec
	for e.runOnce() {
	}
	a := p.share("ada", "shared on the evening of 9 Dec", e1.Add(time.Hour))
	b := p.share("bo", "shared on 10 Dec", day(1).Add(-2*time.Hour))
	// Stopped at 19:00 on 10 Dec, started at 09:00 on 12 Dec.
	e.clock.Set(day(2).Add(13 * time.Hour))
	e.restart()
	sched = e.startDigest(fake)
	if err := e.q.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if ids := e.schedule(sched); len(ids) != 1 {
		t.Fatalf("on start scheduled %v, want one job", ids)
	}
	for e.runOnce() {
	}
	ds := e.digests()
	if len(ds) != 2 {
		t.Fatalf("digests = %d, want 2", len(ds))
	}
	caught := ds[1]
	if caught.PeriodStart != ts(e1) || caught.PeriodEnd != ts(day(2)) || !slices.Equal(caught.EntryIDs, []int64{a, b}) {
		t.Fatalf("caught-up digest = %+v", caught)
	}
	if !strings.Contains(caught.BodyMD, "Entries shared from Wed 9 Dec 20:00 to Fri 11 Dec 20:00, India time.") {
		t.Fatalf("body:\n%s", caught.BodyMD)
	}
	if n := len(fake.Sent()); n != 4 {
		t.Fatalf("messages = %d, want 4", n)
	}
}

// A period older than an existing digest is skipped: that digest took its
// entries.
func TestDigestCoveredPeriodSkipped(t *testing.T) {
	e := newEnv(t)
	p := addPeople(e, "ada")
	p.share("ada", "x", e1.Add(-time.Hour))
	fake := &mail.Fake{}
	d := e.digester(fake)
	e.clock.Set(day(1).Add(time.Minute))
	e.runDigest(d, day(1))
	res := e.runDigest(d, e1)
	if !res.Covered || res.Created || res.Sent != 0 {
		t.Fatalf("result = %+v", res)
	}
	if ds := e.digests(); len(ds) != 1 || len(fake.Sent()) != 1 {
		t.Fatalf("digests = %d, messages = %d", len(ds), len(fake.Sent()))
	}
}

func TestDigestNoEnabledPeople(t *testing.T) {
	e := newEnv(t)
	p := addPeople(e, "ada")
	p.share("ada", "x", e1.Add(-time.Hour))
	if _, err := e.st.DisablePerson(context.Background(), "ada"); err != nil {
		t.Fatal(err)
	}
	fake := &mail.Fake{}
	e.clock.Set(e1.Add(time.Minute))
	res := e.runDigest(e.digester(fake), e1)
	if res.Sent != 0 || len(fake.Sent()) != 0 || len(res.Digest.EntryIDs) != 1 {
		t.Fatalf("result = %+v", res)
	}
	// Delivered to no one, so nothing is left to retry.
	ds := e.digests()
	if len(ds) != 1 || ds[0].DeliveredAt == "" {
		t.Fatalf("digests = %+v", ds)
	}
	if !strings.Contains(ds[0].BodyMD, "## Capture status\n\nNo one is registered.\n") {
		t.Fatalf("body:\n%s", ds[0].BodyMD)
	}
}

func TestDigestBadPayloadFailsAtOnce(t *testing.T) {
	e := newEnv(t)
	e.startDigest(&mail.Fake{})
	id, err := e.q.Enqueue(context.Background(), KindDigest, map[string]string{"due": "yesterday"}, start)
	if err != nil {
		t.Fatal(err)
	}
	e.runOnce()
	if j := e.job(id); j.State != "failed" || j.Attempts != 1 {
		t.Fatalf("job = %+v", j)
	}
}

// Without a Resend key the digest is made but not sent, and the job retries.
// Setting the key and restarting within the retries delivers it.
func TestDigestWaitsForAMailer(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := addPeople(e, "ada")
	p.share("ada", "x", e1.Add(-time.Hour))
	e.clock.Set(e1.Add(30 * time.Second))
	ids := e.schedule(e.startDigest(mail.Disabled{}))
	e.runOnce()
	if j := e.job(ids[0]); j.State != "queued" || !strings.Contains(j.LastError, mail.ErrNotConfigured.Error()) {
		t.Fatalf("job = %+v", j)
	}
	e.clock.Advance(30 * time.Second)
	e.restart()
	fake := &mail.Fake{}
	e.startDigest(fake)
	if err := e.q.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(Backoff(1))
	if !e.runOnce() {
		t.Fatal("retry did not run")
	}
	if len(fake.Sent()) != 1 || e.digests()[0].DeliveredAt == "" {
		t.Fatalf("sent %d, digest %+v", len(fake.Sent()), e.digests()[0])
	}
}

func TestOneLine(t *testing.T) {
	for _, c := range []struct {
		in    string
		limit int
		want  string
	}{
		{"a\n\n\tb  c", 0, "a b c"},
		{"bell\ahere", 0, "bell here"},
		{"left ‮right​", 0, "left right"},
		{"bad \xff byte", 0, "bad byte"},
		{"ōōōōō", 3, "ōōō…"},
		{"ab cd", 3, "ab…"},
		{"short", 10, "short"},
	} {
		if got := oneLine(c.in, c.limit); got != c.want {
			t.Errorf("oneLine(%q, %d) = %q, want %q", c.in, c.limit, got, c.want)
		}
	}
}

func TestDigestKeyIsStable(t *testing.T) {
	k := DigestKey("daily", "2026-12-09T14:30:00.000Z", "Ada@Example.com")
	if k != DigestKey("daily", "2026-12-09T14:30:00.000Z", "ada@example.com") {
		t.Fatal("key depends on address case")
	}
	if k == DigestKey("daily", "2026-12-10T14:30:00.000Z", "ada@example.com") ||
		k == DigestKey("daily", "2026-12-09T14:30:00.000Z", "bo@example.com") {
		t.Fatal("key does not depend on period or recipient")
	}
	if !strings.HasPrefix(k, "nomiso-digest/daily/2026-12-09T14:30:00.000Z/") || strings.Contains(k, "ada") {
		t.Fatalf("key = %q", k)
	}
}
