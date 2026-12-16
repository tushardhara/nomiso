package llm

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	_ "time/tzdata" // tests load Asia/Kolkata whatever the host has

	"github.com/tushardhara/nomiso/internal/store"
)

var india = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		panic(err)
	}
	return loc
}()

// capsNow is 15:00 India time on 10 Dec 2026.
var capsNow = time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)

// clock is a fake clock shared by the store, which stamps llm_usage rows,
// and the caps, which count them.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

type capsEnv struct {
	t     *testing.T
	st    *store.Store
	clock *clock
	dir   string // recordings
}

func newCapsEnv(t *testing.T) *capsEnv {
	t.Helper()
	c := &clock{t: capsNow}
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "nomiso.db"), store.WithClock(c.Now))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &capsEnv{t: t, st: st, clock: c, dir: t.TempDir()}
}

// record makes a recording of req that bills in and out tokens.
func (e *capsEnv) record(req Request, in, out int64) {
	e.t.Helper()
	if _, err := SaveRecording(e.dir, req.JobKind, req.Input, Usage{Model: "test-model-small", InTokens: in, OutTokens: out},
		json.RawMessage(validPlace)); err != nil {
		e.t.Fatal(err)
	}
}

// used writes an llm_usage row now, as an earlier call would have.
func (e *capsEnv) used(kind JobKind, tokens int64) {
	e.t.Helper()
	if err := e.st.RecordLLMUsage(context.Background(), string(kind), "test-model-small", tokens, 0); err != nil {
		e.t.Fatal(err)
	}
}

func (e *capsEnv) capped(next LLM, caps Caps) *Capped {
	if caps.Zone == nil {
		caps.Zone = india
	}
	return &Capped{Next: next, Caps: caps, Usage: e.st, Now: e.clock.Now}
}

func (e *capsEnv) rows() []store.LLMUsage {
	e.t.Helper()
	rows, err := e.st.LLMUsageSince(context.Background(), time.Time{})
	if err != nil {
		e.t.Fatal(err)
	}
	return rows
}

// counting counts the calls that reach the LLM behind the caps.
type counting struct {
	next LLM
	mu   sync.Mutex
	n    int
}

func (c *counting) Complete(ctx context.Context, req Request) (json.RawMessage, Usage, error) {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
	return c.next.Complete(ctx, req)
}

func (c *counting) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

func kindRequest(kind JobKind, input string) Request {
	r := placeRequest(input)
	r.JobKind = kind
	return r
}

func TestCapUnderCapPasses(t *testing.T) {
	e := newCapsEnv(t)
	req := placeRequest(`{"entry": {"id": 1}}`)
	e.record(req, 900, 100)
	e.used(Refresh, 50_000)
	c := e.capped(&Fake{Dir: e.dir, Usage: e.st}, Caps{Daily: 50_000 + Reservation(req)})

	out, u, err := c.Complete(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"thread_id":7,"links":[{"entry_id":412,"relation":"supports","note":"same finding"}]}` {
		t.Fatalf("output = %s", out)
	}
	if u.InTokens != 900 || u.OutTokens != 100 {
		t.Fatalf("usage = %+v", u)
	}
	if rows := e.rows(); len(rows) != 2 {
		t.Fatalf("usage rows = %+v", rows)
	}
	if p := c.Pending(); len(p) != 0 {
		t.Fatalf("reservation not released: %v", p)
	}
}

// A call that could take the day over the cap is refused before it reaches
// the model: nothing is sent, nothing is billed, nothing is recorded.
func TestCapOverCapRefusedBeforeCall(t *testing.T) {
	e := newCapsEnv(t)
	req := placeRequest(`{"entry": {"id": 2}}`)
	e.record(req, 900, 100)
	need := Reservation(req)
	e.used(Place, 10_000)
	e.used(Refresh, 20_000)
	inner := &counting{next: &Fake{Dir: e.dir, Usage: e.st}}
	c := e.capped(inner, Caps{Daily: 30_000 + need - 1})

	_, u, err := c.Complete(context.Background(), req)
	if !errors.Is(err, ErrCapReached) {
		t.Fatalf("err = %v, want ErrCapReached", err)
	}
	var ce *CapError
	if !errors.As(err, &ce) {
		t.Fatalf("err %T is not a *CapError", err)
	}
	wantReset := time.Date(2026, 12, 11, 0, 0, 0, 0, india)
	if ce.JobKind != Place || ce.Kind || ce.Used != 30_000 || ce.Limit != 30_000+need-1 || ce.Need != need || !ce.Reset.Equal(wantReset) {
		t.Fatalf("cap error = %+v", ce)
	}
	for _, want := range []string{"place", "daily token cap reached", "30000 of", "resets 2026-12-11 00:00 IST"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}
	if inner.calls() != 0 || u != (Usage{}) {
		t.Fatalf("refused call reached the model: %d calls, usage %+v", inner.calls(), u)
	}
	if rows := e.rows(); len(rows) != 2 {
		t.Fatalf("refused call wrote usage: %+v", rows)
	}
	if p := c.Pending(); len(p) != 0 {
		t.Fatalf("refused call left a reservation: %v", p)
	}

	// One token more and it fits exactly.
	c.Caps.Daily++
	if _, _, err := c.Complete(context.Background(), req); err != nil {
		t.Fatalf("at exactly the cap: %v", err)
	}
}

// The day is the team's day: usage before midnight India time does not count
// after it, and a refused call says when the cap resets.
func TestCapDayRollover(t *testing.T) {
	e := newCapsEnv(t)
	req := placeRequest(`{"entry": {"id": 3}}`)
	e.record(req, 900, 100)
	caps := Caps{Daily: 100_000}
	c := e.capped(&Fake{Dir: e.dir, Usage: e.st}, caps)

	// 23:50 India time on 10 Dec, which is 18:20 UTC: still 10 Dec there.
	e.clock.Set(time.Date(2026, 12, 10, 23, 50, 0, 0, india))
	e.used(Place, 99_000)
	_, _, err := c.Complete(context.Background(), req)
	var ce *CapError
	if !errors.As(err, &ce) || !ce.Reset.Equal(time.Date(2026, 12, 11, 0, 0, 0, 0, india)) {
		t.Fatalf("before midnight: err = %v", err)
	}

	// 00:00 India time on 11 Dec, 18:30 UTC on 10 Dec: a new day in India,
	// though the same day in UTC.
	e.clock.Set(time.Date(2026, 12, 11, 0, 0, 0, 0, india))
	if _, _, err := c.Complete(context.Background(), req); err != nil {
		t.Fatalf("after midnight India time: %v", err)
	}
	rows := e.rows()
	if last := rows[len(rows)-1]; last.Created != "2026-12-10T18:30:00.000Z" {
		t.Fatalf("new day's row created %s", last.Created)
	}

	// Usage of the new day counts again.
	e.used(Place, 100_000)
	if _, _, err := c.Complete(context.Background(), req); !errors.Is(err, ErrCapReached) {
		t.Fatalf("new day over cap: err = %v", err)
	}
}

func TestCapPerKind(t *testing.T) {
	e := newCapsEnv(t)
	place := kindRequest(Place, `{"entry": {"id": 4}}`)
	refresh := kindRequest(Refresh, `{"thread": {"id": 4}}`)
	e.record(place, 900, 100)
	e.record(refresh, 900, 100)
	need := Reservation(refresh)
	e.used(Refresh, 5_000)
	e.used(Place, 50_000)
	inner := &counting{next: &Fake{Dir: e.dir, Usage: e.st}}
	c := e.capped(inner, Caps{Daily: 1_000_000, Kind: map[JobKind]int64{Refresh: 5_000 + need - 1}})

	_, _, err := c.Complete(context.Background(), refresh)
	var ce *CapError
	if !errors.As(err, &ce) || !ce.Kind || ce.JobKind != Refresh || ce.Used != 5_000 {
		t.Fatalf("refresh over its own cap: err = %v (%+v)", err, ce)
	}
	if !strings.Contains(err.Error(), "daily token cap for refresh reached") {
		t.Fatalf("error = %v", err)
	}
	// Other kinds' usage does not count against refresh's cap, and place
	// has no cap of its own.
	if _, _, err := c.Complete(context.Background(), place); err != nil {
		t.Fatalf("place: %v", err)
	}
	if inner.calls() != 1 {
		t.Fatalf("%d calls reached the model, want 1", inner.calls())
	}

	// A kind's usage counts toward the cap across all kinds too.
	c.Caps = Caps{Daily: 56_000 + need - 1, Zone: india, Kind: map[JobKind]int64{Refresh: 1_000_000}}
	if _, _, err := c.Complete(context.Background(), refresh); !errors.As(err, &ce) || ce.Kind {
		t.Fatalf("refresh over the total: err = %v", err)
	}
}

// gate holds calls in flight: each one's usage row waits until released.
type gate struct {
	next    UsageRecorder
	arrived chan struct{}
	release chan struct{}
}

func (g *gate) RecordLLMUsage(ctx context.Context, kind, model string, in, out int64) error {
	g.arrived <- struct{}{}
	<-g.release
	return g.next.RecordLLMUsage(ctx, kind, model, in, out)
}

// Calls in flight hold their reservations, so concurrent calls cannot all
// pass a check made before any of them is billed.
func TestCapConcurrentCallsBound(t *testing.T) {
	e := newCapsEnv(t)
	req := placeRequest(`{"entry": {"id": 5}}`)
	e.record(req, 900, 100)
	need := Reservation(req)
	const calls, room = 8, 3
	g := &gate{next: e.st, arrived: make(chan struct{}, calls), release: make(chan struct{})}
	limit := room*need + need/2
	c := e.capped(&Fake{Dir: e.dir, Usage: g}, Caps{Daily: limit})

	errs := make(chan error, calls)
	var wg sync.WaitGroup
	for range calls {
		wg.Go(func() {
			_, _, err := c.Complete(context.Background(), req)
			errs <- err
		})
	}
	timeout := time.After(10 * time.Second)
	refused := 0
	for arrived := 0; arrived < room || refused < calls-room; {
		select {
		case <-g.arrived:
			arrived++
		case err := <-errs:
			if !errors.Is(err, ErrCapReached) {
				t.Fatalf("while %d calls are in flight: err = %v", arrived, err)
			}
			refused++
		case <-timeout:
			t.Fatalf("stuck: %d in flight, %d refused", arrived, refused)
		}
	}
	if p := c.Pending()[Place]; p != room*need {
		t.Fatalf("reserved %d, want %d", p, room*need)
	}
	close(g.release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("admitted call: %v", err)
		}
	}
	var total int64
	for _, r := range e.rows() {
		total += r.InTokens + r.OutTokens
	}
	if total != room*1000 || total > limit {
		t.Fatalf("billed %d tokens, want %d within the cap %d", total, room*1000, limit)
	}
	if p := c.Pending(); len(p) != 0 {
		t.Fatalf("reservations left: %v", p)
	}
}

// A reservation is released when the call fails too, and a failed call that
// was never billed uses nothing.
func TestCapReleasesOnError(t *testing.T) {
	e := newCapsEnv(t)
	req := placeRequest(`{"entry": {"id": "no recording"}}`)
	c := e.capped(&Fake{Dir: e.dir, Usage: e.st}, Caps{Daily: 100_000})
	if _, _, err := c.Complete(context.Background(), req); !errors.Is(err, ErrNoRecording) {
		t.Fatalf("err = %v", err)
	}
	if p := c.Pending(); len(p) != 0 {
		t.Fatalf("reservation not released: %v", p)
	}
}

// Never unlimited by accident: caps with no daily value refuse every call.
func TestCapZeroValueRefuses(t *testing.T) {
	e := newCapsEnv(t)
	req := placeRequest(`{"entry": {"id": 6}}`)
	e.record(req, 900, 100)
	inner := &counting{next: &Fake{Dir: e.dir, Usage: e.st}}
	c := &Capped{Next: inner, Usage: e.st, Now: e.clock.Now}
	if _, _, err := c.Complete(context.Background(), req); !errors.Is(err, ErrCapReached) || inner.calls() != 0 {
		t.Fatalf("zero caps: err = %v, %d calls", err, inner.calls())
	}
}

func TestCapsFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	c, err := CapsFromEnv(env(nil), india)
	if err != nil {
		t.Fatal(err)
	}
	if c.Daily != DefaultDailyTokens || !c.DailyDefault || len(c.Kind) != 0 || c.Zone != india {
		t.Fatalf("defaults = %+v", c)
	}
	// Empty, as a raw env file sets an empty line, is unset.
	c, err = CapsFromEnv(env(map[string]string{EnvDailyTokens: " ", EnvKindTokens(Place): ""}), india)
	if err != nil || c.Daily != DefaultDailyTokens || len(c.Kind) != 0 {
		t.Fatalf("empty values: %+v, %v", c, err)
	}

	c, err = CapsFromEnv(env(map[string]string{
		"NOMISO_LLM_DAILY_TOKENS":         "400000",
		"NOMISO_LLM_DAILY_TOKENS_REFRESH": " 80000 ",
		"NOMISO_LLM_DAILY_TOKENS_REVIEW":  "40000",
	}), india)
	if err != nil {
		t.Fatal(err)
	}
	if c.Daily != 400_000 || c.DailyDefault || c.Kind[Refresh] != 80_000 || c.Kind[Review] != 40_000 || len(c.Kind) != 2 {
		t.Fatalf("caps = %+v", c)
	}

	for _, bad := range []string{"0", "-1", "lots", "3e5", "300,000", "300000.5", "unlimited"} {
		for _, name := range []string{EnvDailyTokens, EnvKindTokens(Review)} {
			_, err := CapsFromEnv(env(map[string]string{name: bad}), india)
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("%s=%q: err = %v", name, bad, err)
			}
		}
	}
	// The retired digest's cap is not read, whatever it holds (internal/config
	// warns about it).
	if c, err := CapsFromEnv(env(map[string]string{"NOMISO_LLM_DAILY_TOKENS_DIGEST": "lots"}), india); err != nil || len(c.Kind) != 0 {
		t.Fatalf("retired digest cap: %+v, %v", c, err)
	}
}

func TestCapsDescribeAndWarnings(t *testing.T) {
	c := Caps{Daily: DefaultDailyTokens, DailyDefault: true, Zone: india}
	if got, want := c.Describe(), "daily token cap 300000 (the default; set NOMISO_LLM_DAILY_TOKENS), per Asia/Kolkata day; no per-kind caps"; got != want {
		t.Fatalf("Describe = %q, want %q", got, want)
	}
	if w := c.Warnings(); len(w) != 0 {
		t.Fatalf("warnings = %q", w)
	}
	c = Caps{Daily: 10_000, Zone: india, Kind: map[JobKind]int64{Review: 40_000, Place: 5_000}}
	if got, want := c.Describe(), "daily token cap 10000, per Asia/Kolkata day; per kind: place 5000, review 40000"; got != want {
		t.Fatalf("Describe = %q, want %q", got, want)
	}
	w := c.Warnings()
	if len(w) != 2 || !strings.Contains(w[0], "daily token cap 10000") || !strings.Contains(w[1], "place token cap 5000") {
		t.Fatalf("warnings = %q", w)
	}
}

func TestReservation(t *testing.T) {
	small := placeRequest(`{"entry": {"id": 7}}`)
	big := placeRequest(`{"entry": {"id": 7, "body": "` + strings.Repeat("x", 20_000) + `"}}`)
	if Reservation(small) <= DefaultMaxTokens+RequestOverhead {
		t.Fatalf("small reservation %d does not count the input", Reservation(small))
	}
	if d := Reservation(big) - Reservation(small); d < 10_000 || d > 10_010 {
		t.Fatalf("20,000 more bytes reserve %d more tokens, want about 10,000", d)
	}
	small.MaxTokens = 2000
	if d := Reservation(placeRequest(`{"entry": {"id": 7}}`)) - Reservation(small); d != DefaultMaxTokens-2000 {
		t.Fatalf("MaxTokens 2000 reserves %d less, want %d", d, DefaultMaxTokens-2000)
	}
	// Layout does not change it: the canonical input is what is sent.
	if Reservation(placeRequest("{ \"entry\" :\n {\"id\": 7}\n}")) != Reservation(placeRequest(`{"entry":{"id":7}}`)) {
		t.Fatal("whitespace changed the reservation")
	}
}

// Embedding calls (embed.Metered's rows) have their own cap: a day of them
// does not stop generation.
func TestCapIgnoresEmbeddingUsage(t *testing.T) {
	e := newCapsEnv(t)
	req := placeRequest(`{"entry": {"id": 1}}`)
	e.record(req, 900, 100)
	e.used(EmbedUsageKind, 5_000_000)
	c := e.capped(&Fake{Dir: e.dir, Usage: e.st}, Caps{Daily: Reservation(req)})
	if _, _, err := c.Complete(context.Background(), req); err != nil {
		t.Fatalf("refused because of embedding usage: %v", err)
	}
}

// The monthly cap counts the calendar month in the team's zone, across
// days and kinds, and resets on the 1st; embedding rows are outside it.
func TestCapMonthly(t *testing.T) {
	e := newCapsEnv(t)
	req := placeRequest(`{"entry": {"id": 3}}`)
	e.record(req, 900, 100)
	need := Reservation(req)
	c := e.capped(&Fake{Dir: e.dir, Usage: e.st}, Caps{Daily: 10 * need, Monthly: 3 * need})

	e.clock.Set(time.Date(2026, 12, 2, 10, 0, 0, 0, india))
	e.used(Refresh, need)
	e.used(EmbedUsageKind, 50*need)
	e.clock.Set(time.Date(2026, 12, 31, 23, 0, 0, 0, india))
	e.used(Review, need)
	// Two of three used this month, on other days: one more call fits
	// only if it stays within the month's cap, and this one would not
	// once the earlier call's usage is counted.
	e.used(Place, need/2)
	_, _, err := c.Complete(context.Background(), req)
	var ce *CapError
	if !errors.As(err, &ce) || !ce.Monthly || !ce.Reset.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, india)) ||
		!strings.Contains(err.Error(), "monthly token cap") {
		t.Fatalf("over the month's cap: %v", err)
	}
	// 1 Jan in India: a new month.
	e.clock.Set(time.Date(2027, 1, 1, 0, 0, 0, 0, india))
	if _, _, err := c.Complete(context.Background(), req); err != nil {
		t.Fatalf("new month: %v", err)
	}
}

func TestCapsFromEnvMonthly(t *testing.T) {
	c, err := CapsFromEnv(func(k string) string {
		if k == EnvMonthlyTokens {
			return "2000000"
		}
		return ""
	}, nil)
	if err != nil || c.Monthly != 2_000_000 || !strings.Contains(c.Describe(), "monthly token cap 2000000") {
		t.Fatalf("%+v, %v", c, err)
	}
	if c, _ := CapsFromEnv(func(string) string { return "" }, nil); c.Monthly != 0 || strings.Contains(c.Describe(), "monthly") {
		t.Fatalf("unset: %+v", c)
	}
	if _, err := CapsFromEnv(func(k string) string {
		if k == EnvMonthlyTokens {
			return "0"
		}
		return ""
	}, nil); err == nil {
		t.Fatal("0 accepted")
	}
}
