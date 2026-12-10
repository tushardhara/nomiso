// Package eval runs the M2 and M3 exit checks (PRD 17) on the seeded
// dataset from end to end, and scores the result against the dataset's
// answer key.
//
// One run takes a scratch database holding the dataset alone, loaded
// unplaced (`nomisod admin seed -unplaced`), and drives the real job queue
// with the real handlers on the dataset's calendar (Scenario): job place
// for every shared entry, job refresh for every stale thread, job review,
// the daily digest and the meeting brief, then get_team_context, then the
// withdrawal of an entry an understanding cites and the refresh that
// follows. Every model call goes through the token caps. Then it scores,
// mechanically, from the database and from what the jobs sent to the model:
// placement against the expected threads; the planted contradiction,
// duplicate and superseded finding; every synthesised sentence citing a
// shared entry; the withdrawal gone within one refresh; and no draft,
// withdrawn or personal text in what the model was sent.
//
// The same run serves two callers. The offline eval (internal/jobs,
// TestEvalSeededDataset) replays recordings written from the answer key: it
// proves the pipeline and the checks, not a model. `nomisod admin eval`
// calls the configured Claude models: its scorecard is the evidence the M2
// and M3 exit criteria need. Nothing here decides which.
package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/tushardhara/nomiso/internal/bench"
	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
)

// Defaults for a run.
const (
	// LiveMaxAttempts is how often a live job is tried: a rejected answer
	// costs a call each time, so fewer than the server's six.
	LiveMaxAttempts = 3
	// LivePoll is how long a live run waits between looks at the queue
	// while a retry waits.
	LivePoll = 2 * time.Second
)

// LiveBackoff is the wait before retry n of a live run: 30 seconds, then 2
// minutes. The server's backoff (jobs.Backoff) waits an hour by the fourth
// try; an eval has a person waiting.
func LiveBackoff(n int) time.Duration {
	if n <= 1 {
		return 30 * time.Second
	}
	return 2 * time.Minute
}

// Config is one run.
type Config struct {
	// Store is the scratch database, opened as nomisod opens it (with
	// store.WithDigestRender(jobs.CorrectedDigestRender(zone)), so a
	// withdrawal renders a stored digest again). It must hold the dataset
	// alone, loaded unplaced and untouched since (Ready). Run works on a
	// copy clocked by the scenario's clock.
	Store   *store.Store
	Dataset seed.Dataset
	Zone    *time.Location // jobs.TeamZone
	// NewLLM returns the model the jobs call. Its usage rows go to usage,
	// the store on the scenario's clock, so the caps count them on the
	// scenario's days. Run puts the caps in front of it.
	NewLLM func(usage llm.UsageRecorder) (llm.LLM, error)
	Caps   llm.Caps
	Prices llm.Prices // for the scorecard's cost; may be empty
	// Live: the answers come from a model. The clock then moves on with
	// Wall from each stage's time, retries wait for real, and the
	// scorecard says so.
	Live bool
	// Answers says what answered, for the scorecard: the models, or the
	// recordings.
	Answers string
	Wall    func() time.Time // a live run's wall clock; default time.Now
	// Timeout bounds a live run on the wall clock; 0 means no bound. A
	// stage that would wait past it stops the run.
	Timeout time.Duration
	Poll    time.Duration // default LivePoll
	// MaxAttempts per job: default LiveMaxAttempts live, 1 offline, so a
	// missing recording fails at once instead of hiding behind a retry the
	// frozen clock never reaches.
	MaxAttempts int
	Backoff     func(n int) time.Duration // default LiveBackoff
	Logf        func(format string, args ...any)
}

// Call is one request a job made of the model.
type Call struct {
	Stage string
	Kind  llm.JobKind
	Input json.RawMessage
	// Sent: the request passed the caps and reached the model (or the
	// recordings). A request the caps refused was never sent.
	Sent bool
	Err  error
	// Reserved is what the caps held for it (llm.Reservation): the input
	// estimated at half a token per byte plus llm.RequestOverhead, and
	// MaxTokens of output.
	Reserved  int64
	MaxTokens int
}

// InputEstimate is Reserved without the output allowance: the caps'
// estimate of the call's input tokens.
func (c Call) InputEstimate() int64 { return c.Reserved - int64(c.MaxTokens) }

// Report is what a run did and how it scored.
type Report struct {
	Scorecard Scorecard
	Calls     []Call
	Mail      []mail.Message // what the digest and the brief would have emailed
}

// ErrNotReady refuses a database the eval must not run on.
var ErrNotReady = errors.New("eval: not a fresh scratch database for this dataset")

// Ready checks that st holds the dataset alone (seed.Identify), loaded
// unplaced, and that nothing has run on it since: no job has been tried and
// no model call is recorded. An eval run withdraws an entry, so a database
// it ran on fails the first check from then on: every run needs a fresh
// scratch database.
func Ready(ctx context.Context, st *store.Store, ds seed.Dataset) (seed.Loaded, error) {
	l, err := seed.Identify(ctx, st, ds)
	if errors.Is(err, seed.ErrNotSeeded) {
		return seed.Loaded{}, fmt.Errorf("%w: %w (an eval run withdraws an entry, so a database it ran on is refused too)", ErrNotReady, err)
	}
	if err != nil {
		return seed.Loaded{}, err
	}
	if !l.Unplaced {
		return seed.Loaded{}, fmt.Errorf("%w: dataset %s was loaded with its threads; load it with -unplaced, so job place has the entries to place", ErrNotReady, ds.Name)
	}
	js, err := st.JobStates(ctx, time.Now())
	if err != nil {
		return seed.Loaded{}, err
	}
	if js.Attempted > 0 || js.Running > 0 || js.Done > 0 || js.Failed > 0 {
		return seed.Loaded{}, fmt.Errorf("%w: jobs have run on it already (%d done, %d failed); a nomisod or an earlier eval used it", ErrNotReady, js.Done, js.Failed)
	}
	usage, err := st.LLMUsageSince(ctx, time.Time{})
	if err != nil {
		return seed.Loaded{}, err
	}
	if len(usage) > 0 {
		return seed.Loaded{}, fmt.Errorf("%w: it records %d model calls already", ErrNotReady, len(usage))
	}
	return l, nil
}

// recorder keeps every request on its way to the caps and the model.
type recorder struct {
	next  llm.LLM
	mu    sync.Mutex
	stage string
	calls []Call
}

func (r *recorder) Complete(ctx context.Context, req llm.Request) (json.RawMessage, llm.Usage, error) {
	out, u, err := r.next.Complete(ctx, req)
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = llm.DefaultMaxTokens
	}
	r.mu.Lock()
	r.calls = append(r.calls, Call{Stage: r.stage, Kind: req.JobKind, Input: slices.Clone(req.Input),
		Sent: !errors.Is(err, llm.ErrCapReached), Err: err, Reserved: llm.Reservation(req), MaxTokens: maxTokens})
	r.mu.Unlock()
	return out, u, err
}

func (r *recorder) setStage(s string) {
	r.mu.Lock()
	r.stage = s
	r.mu.Unlock()
}

func (r *recorder) snapshot() []Call {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

// Stage names, in the order they run.
const (
	StagePlace    = "place"
	StageRefresh  = "refresh"
	StageReview   = "review"
	StageDigest   = "digest"
	StageBrief    = "brief"
	StageTeam     = "team"
	StageWithdraw = "withdraw"
)

// Stage is what one stage of the pipeline did.
type Stage struct {
	Name string
	At   time.Time // the scenario's time when it started
	Ran  bool      // it started
	Done bool      // it finished: nothing left due or running
	// Problem says why it did not finish; "" if it did.
	Problem string
	Calls   int // model calls sent
	Refused int // calls the token caps refused
	Failed  int // jobs that failed for good in it
	Note    string
}

// teamLimits are get_team_context's (mcpserver).
var teamLimits = jobs.TeamLimits{EntriesPerPerson: 8, ThreadsPerPerson: 6, Threads: 8, Understanding: 600,
	Insights: 5, Conflicts: 5, Decisions: 10, Questions: 10}

// run is one run in progress.
type run struct {
	cfg      Config
	sc       Scenario
	clock    *Clock
	st       *store.Store
	q        *jobs.Queue
	rec      *recorder
	mailer   *mail.Fake
	deadline time.Time // wall clock; zero: none
	stages   []*Stage
	stopped  string // the stage that did not finish, if any
}

// Run runs the pipeline on cfg.Store and scores it. An error means the run
// could not start (a database that is not Ready, a missing model); a stage
// that does not finish is reported in the scorecard instead, and the
// stages after it do not run.
func Run(ctx context.Context, cfg Config) (Report, error) {
	if cfg.Store == nil || cfg.NewLLM == nil || cfg.Zone == nil {
		return Report{}, errors.New("eval: a run needs a store, a model and a zone")
	}
	if cfg.Poll <= 0 {
		cfg.Poll = LivePoll
	}
	if cfg.Backoff == nil {
		cfg.Backoff = LiveBackoff
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 1
		if cfg.Live {
			cfg.MaxAttempts = LiveMaxAttempts
		}
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	sc, err := ScenarioFor(cfg.Dataset, cfg.Zone)
	if err != nil {
		return Report{}, err
	}
	var wall func() time.Time
	if cfg.Live {
		if cfg.Wall == nil {
			cfg.Wall = time.Now
		}
		wall = cfg.Wall
	}
	clock := NewClock(sc.Place, wall)
	st := cfg.Store.Clocked(clock.Now)
	loaded, err := Ready(ctx, st, cfg.Dataset)
	if err != nil {
		return Report{}, err
	}
	inner, err := cfg.NewLLM(st)
	if err != nil {
		return Report{}, fmt.Errorf("eval: %w", err)
	}
	r := &run{cfg: cfg, sc: sc, clock: clock, st: st, mailer: &mail.Fake{}}
	if cfg.Live && cfg.Timeout > 0 {
		r.deadline = wall().Add(cfg.Timeout)
	}
	r.rec = &recorder{next: &llm.Capped{Next: inner, Caps: cfg.Caps, Usage: st, Now: clock.Now}}
	r.q = &jobs.Queue{Store: st, Now: clock.Now, MaxAttempts: cfg.MaxAttempts, Backoff: cfg.Backoff, Logf: cfg.Logf}
	r.register()

	f := &facts{ds: cfg.Dataset, key: cfg.Dataset.AnswerKey(), ids: loaded.Entries, sc: sc}
	r.pipeline(ctx, f)
	card, err := r.score(ctx, f)
	if err != nil {
		return Report{}, err
	}
	return Report{Scorecard: card, Calls: r.rec.snapshot(), Mail: r.mailer.Sent()}, nil
}

// register adds the handlers of the jobs the pipeline runs, as nomisod
// does, and no others: no retention (it would delete the dataset's draft by
// the wall clock), no scheduler, and a mailer that keeps the messages,
// since the recipients are made up.
func (r *run) register() {
	logf := r.cfg.Logf
	q, st, now := r.q, r.st, r.clock.Now
	q.Handle(jobs.KindPlace, (&jobs.Placer{Store: st, LLM: r.rec, Queue: q, Now: now, Logf: logf}).Handle)
	refresher := &jobs.Refresher{Store: st, LLM: r.rec, Queue: q, Now: now, Logf: logf}
	q.Handle(jobs.KindRefresh, refresher.Handle)
	q.Handle(jobs.KindReview, (&jobs.Reviewer{Store: st, LLM: r.rec, Queue: q, Zone: r.cfg.Zone, Now: now, Logf: logf}).Handle)
	digester := &jobs.Digester{Store: st, Mailer: r.mailer, Zone: r.cfg.Zone, Now: now, Logf: logf,
		Write: (&jobs.DigestWriter{LLM: r.rec, Zone: r.cfg.Zone}).Write}
	q.Handle(jobs.KindDigest, digester.Handle)
	q.Handle(jobs.KindMeetingBrief, digester.HandleBrief)
}

// pipeline runs the stages in order until one does not finish.
func (r *run) pipeline(ctx context.Context, f *facts) {
	due := func(t time.Time) jobs.Due { return jobs.Due{Due: t.UTC().Format(store.TimeLayout)} }
	steps := []struct {
		name string
		at   time.Time
		do   func(*Stage) error
	}{
		{StagePlace, r.sc.Place, func(s *Stage) error {
			// The load queued job place for every shared entry, as
			// sharing does (store); this only runs the queue.
			r.drain(ctx, s)
			if s.Done {
				f.placed = true
				rep, err := r.retrieval(ctx, f)
				if err != nil {
					return err
				}
				f.retrieval = rep
				if f.draftFiled, err = r.fileDraft(ctx, f); err != nil {
					return err
				}
				if f.draftFiled != "" {
					s.Note = f.draftFiled
				}
			}
			return nil
		}},
		{StageRefresh, r.sc.Refresh, func(s *Stage) error {
			n, err := jobs.EnqueueStale(ctx, r.st, r.clock.Now())
			if err != nil {
				return err
			}
			s.Note = fmt.Sprintf("%d stale threads queued", n)
			r.drain(ctx, s)
			return nil
		}},
		{StageReview, r.sc.Review, func(s *Stage) error {
			now := r.clock.Now()
			if _, err := r.q.Enqueue(ctx, jobs.KindReview, jobs.ReviewPayload{Due: now.UTC().Format(store.TimeLayout), By: "eval"}, now); err != nil {
				return err
			}
			r.drain(ctx, s)
			return nil
		}},
		{StageDigest, r.sc.DigestDue, func(s *Stage) error {
			if _, err := r.q.Enqueue(ctx, jobs.KindDigest, due(r.sc.DigestDue), r.sc.DigestDue); err != nil {
				return err
			}
			r.drain(ctx, s)
			return nil
		}},
		{StageBrief, r.sc.BriefDue, func(s *Stage) error {
			if _, err := r.q.Enqueue(ctx, jobs.KindMeetingBrief, due(r.sc.BriefDue), r.sc.BriefDue); err != nil {
				return err
			}
			r.drain(ctx, s)
			return nil
		}},
		{StageTeam, r.sc.Team, func(s *Stage) error {
			tm, err := jobs.TeamContext(ctx, r.st, jobs.TeamQuery{Limits: teamLimits}, r.clock.Now(), r.cfg.Zone)
			if err != nil {
				s.Problem = "get_team_context: " + err.Error()
				return nil
			}
			f.team = &tm
			s.Done = true
			s.Note = fmt.Sprintf("%d people, %d threads, %d open insights, %d proposed contradictions or duplicates, %d decisions listed",
				len(tm.People), len(tm.Threads), len(tm.Insights), len(tm.Conflicts), len(tm.Decisions))
			return nil
		}},
		{StageWithdraw, r.sc.Withdraw, func(s *Stage) error {
			// Everything before is scored as it stood before the
			// withdrawal, which dismisses insights and corrects digests.
			if err := f.gather(ctx, r.st, r.cfg.Zone); err != nil {
				return err
			}
			f.before = f.snap
			return r.withdraw(ctx, s, f)
		}},
	}
	for _, step := range steps {
		s := &Stage{Name: step.name}
		r.stages = append(r.stages, s)
		if r.stopped != "" {
			s.Problem = "not run: stage " + r.stopped + " did not finish"
			continue
		}
		r.clock.Set(step.at)
		s.At, s.Ran = r.clock.Now(), true
		r.rec.setStage(step.name)
		before := len(r.rec.snapshot())
		failedBefore := r.failedCount(ctx)
		if err := step.do(s); err != nil && s.Problem == "" {
			s.Problem = err.Error()
		}
		for _, c := range r.rec.snapshot()[before:] {
			if c.Sent {
				s.Calls++
			} else {
				s.Refused++
			}
		}
		s.Failed = r.failedCount(ctx) - failedBefore
		if s.Refused > 0 && !s.Done {
			s.Problem += fmt.Sprintf("; the token caps refused %d calls (%s)", s.Refused, r.cfg.Caps.Describe())
		}
		if !s.Done {
			r.stopped = step.name
		}
		r.cfg.Logf("eval: stage %s: done %v, %d calls, %d refused, %d failed jobs %s", s.Name, s.Done, s.Calls, s.Refused, s.Failed, s.Problem)
	}
	if f.snap == nil {
		// The run stopped before the withdrawal: score what there is.
		if err := f.gather(ctx, r.st, r.cfg.Zone); err == nil {
			f.before = f.snap
		}
	}
}

func (r *run) failedCount(ctx context.Context) int {
	js, err := r.st.JobStates(ctx, r.clock.Now())
	if err != nil {
		return 0
	}
	return js.Failed
}

// drain runs due jobs until nothing is due or running. A live run waits for
// jobs queued for later (a retry's backoff) while they fall due before the
// deadline; a frozen clock never reaches them, so offline they are left and
// reported. A token cap queues its job at the cap's reset, hours away on
// the scenario's clock: the stage stops there.
func (r *run) drain(ctx context.Context, s *Stage) {
	for {
		if err := ctx.Err(); err != nil {
			s.Problem = "stopped: " + err.Error()
			return
		}
		if !r.deadline.IsZero() && r.cfg.Wall().After(r.deadline) {
			s.Problem = fmt.Sprintf("timed out after %s", r.cfg.Timeout)
			return
		}
		ran, err := r.q.RunOnce(ctx)
		if err != nil {
			s.Problem = err.Error()
			return
		}
		if ran {
			continue
		}
		now := r.clock.Now()
		js, err := r.st.JobStates(ctx, now)
		if err != nil {
			s.Problem = err.Error()
			return
		}
		if js.Running == 0 && js.Later == 0 {
			s.Done = true
			return
		}
		wait := js.NextLater.Sub(now)
		if !r.cfg.Live {
			s.Problem = fmt.Sprintf("%d jobs wait until %s, which a frozen clock never reaches", js.Later, js.NextLater.In(r.cfg.Zone).Format("Mon 2 Jan 15:04"))
			return
		}
		if !r.deadline.IsZero() && r.cfg.Wall().Add(wait).After(r.deadline) {
			s.Problem = fmt.Sprintf("%d jobs wait until %s (a retry's backoff, or a token cap's reset), past the run's %s limit",
				js.Later, js.NextLater.In(r.cfg.Zone).Format("Mon 2 Jan 15:04"), r.cfg.Timeout)
			return
		}
		sleep := min(max(wait, 0), r.cfg.Poll)
		if sleep <= 0 {
			sleep = r.cfg.Poll
		}
		select {
		case <-ctx.Done():
		case <-time.After(sleep):
		}
	}
}

// retrieval runs the M2 retrieval benchmark (no model) on the threads job
// place has just made, before anything is withdrawn.
func (r *run) retrieval(ctx context.Context, f *facts) (*bench.Report, error) {
	set, err := bench.Get(f.ds.Name)
	if err != nil {
		return nil, nil // no benchmark for this dataset
	}
	rep, err := bench.Run(ctx, r.st, set, f.ds, f.ids)
	if err != nil {
		return nil, fmt.Errorf("eval: retrieval benchmark: %w", err)
	}
	return &rep, nil
}

// fileDraft puts the dataset's draft in the thread job place made for its
// expected thread, as its author may (it stays a draft), so refresh, review
// and the digest have it within reach and must still never send it (PRD
// 18, as TestRefreshSeededDataset does). The thread is the one most of the
// expected thread's shared entries are in. It says what it did; "" if there
// is no draft or no such thread.
func (r *run) fileDraft(ctx context.Context, f *facts) (string, error) {
	for _, k := range casesOf(f.key, "draft") {
		var ke seed.KeyEntry
		for _, e := range f.key.Entries {
			if e.Key == k {
				ke = e
			}
		}
		if ke.Thread == "" {
			continue
		}
		votes := map[int64]int{}
		for _, e := range f.key.Entries {
			if id, ok := f.ids[e.Key]; ok && e.Thread == ke.Thread {
				sub, err := r.st.PlaceSubject(ctx, id)
				if err != nil {
					return "", err
				}
				if sub.ThreadID != 0 {
					votes[sub.ThreadID]++
				}
			}
		}
		var thread int64
		for t, n := range votes {
			if n > votes[thread] || (n == votes[thread] && t < thread) {
				thread = t
			}
		}
		if thread == 0 {
			continue
		}
		author, err := r.st.PersonByName(ctx, ke.Author)
		if err != nil {
			return "", err
		}
		drafts, err := r.st.OwnEntries(ctx, author.ID, store.StatusDraft, 100)
		if err != nil {
			return "", err
		}
		for _, d := range drafts {
			if d.Title != ke.Title {
				continue
			}
			if err := r.st.SetEntryThread(ctx, store.Actor{PersonID: author.ID, Via: "web"}, d.ID, thread); err != nil {
				return "", err
			}
			return fmt.Sprintf("its author filed the draft %s in thread %d, where it stays a draft", k, thread), nil
		}
	}
	return "", nil
}

// withdraw withdraws an entry an understanding cites, as its author does
// with delete_entry, and runs the queue: the withdrawal queues one refresh
// of its thread (PRD 10.5 step 3).
func (r *run) withdraw(ctx context.Context, s *Stage, f *facts) error {
	key, id, thread := pickWithdrawal(f)
	if key == "" {
		s.Problem = "no understanding cites an entry outside the planted cases, so there is nothing to withdraw"
		return nil
	}
	sub, err := r.st.PlaceSubject(ctx, id)
	if err != nil {
		return err
	}
	f.withdrawn = &withdrawal{key: key, id: id, thread: thread, firstCall: len(r.rec.snapshot())}
	if _, err := r.st.Withdraw(ctx, sub.AuthorID, id, "admin"); err != nil {
		return err
	}
	th, err := r.st.Thread(ctx, thread)
	if err != nil {
		return err
	}
	f.withdrawn.understandingAt = th.Understanding
	f.withdrawn.staleAt = th.Stale
	s.Note = fmt.Sprintf("%s (entry %d) withdrawn by its author; the refresh it queued ran", key, id)
	r.drain(ctx, s)
	return nil
}
