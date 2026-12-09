package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/store"
)

// KindDigest is the daily digest job. The rows it writes have digests.kind
// 'daily' (store.DigestDaily).
const KindDigest = "digest"

// The daily digest is due at 20:00 in TeamZone: PRD section 14, "Daily
// digest (20:00 Asia/Kolkata)".
const (
	DigestHour   = 20
	DigestMinute = 0
)

// DigestFirstPeriod is how far back the very first digest reaches. Every
// later one starts where the previous one ended.
const DigestFirstPeriod = 24 * time.Hour

// digests.synthesis values (PRD 6): the template digest, and the one the LLM
// writes (PRD 14; the writer comes in PR 21 as Digester.Write).
const (
	DigestSynthesis    = "template"
	DigestSynthesisLLM = "llm"
)

// digestBodyRunes caps how much of an entry's body the digest quotes.
const digestBodyRunes = 200

// DigestSchedule runs the digest daily at 20:00 in loc (TeamZone).
func DigestSchedule(loc *time.Location) Schedule {
	return Daily(KindDigest, DigestHour, DigestMinute, loc)
}

// Digester builds the daily template digest and emails it to every enabled
// person (PRD 14).
//
// Exactly once: the digests row is created first (UNIQUE (kind, period_end)),
// then the stored body is sent to each enabled person, then delivered_at is
// set. A retry after a crash or a failed send finds the row and sends the
// same stored body again, with the same Idempotency-Key per recipient, so
// Resend does not deliver it twice: "Idempotency keys are kept in the system
// for 24 hours", and a repeat with the same key and payload gets "the same
// response, without actually sending the email again"; the same key with a
// different payload is refused with 409 invalid_idempotent_request, which is
// why a retry never re-renders
// (https://resend.com/docs/dashboard/emails/idempotency-keys, checked
// 10 Dec 2026). The queue's retries end about 5 h 40 min after the first
// attempt (Backoff), inside those 24 hours. A job requeued after the server
// was down for more than a day can send twice to people who already had it.
//
// Each person gets their own message rather than one message to all: Resend
// takes up to 50 addresses in "to"
// (https://resend.com/docs/api-reference/emails/send-email, checked
// 10 Dec 2026), but one message per person gives each its own idempotency
// key, and a failure for one address does not hold up the others.
//
// Template fallback (PRD 14: "If the LLM is unavailable or over budget, the
// template version ... is sent and labelled as such"). With Write set, a new
// digest is first written by it from the period's input, read outside the
// write transaction (store.PeekDigest), because a model call takes minutes
// and records its own llm_usage row. If Write fails for any reason (the
// token cap, no LLM configured, a rejected output, an API error) or the
// period's entries changed while it ran, the template is stored instead,
// with a line that says why, and the job goes on to send it: the fallback is
// not a job failure. The choice is stored with the body (digests.synthesis),
// so a retry resends what was stored and never calls Write again.
type Digester struct {
	Store  *store.Store
	Mailer mail.Mailer
	Zone   *time.Location   // TeamZone
	Now    func() time.Time // default time.Now
	Logf   func(format string, args ...any)

	// Write writes the LLM digest from the period's input. Nil: the
	// template digest only (M1). Its error goes to the log, so like every
	// llm error it must not quote the input or the output.
	Write func(ctx context.Context, in store.DigestInput) (string, error)
}

func (d *Digester) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *Digester) logf(format string, args ...any) {
	if d.Logf != nil {
		d.Logf(format, args...)
	}
}

// DigestResult is what one digest run did.
type DigestResult struct {
	Digest  store.Digest
	Created bool // the digests row was made by this run
	Covered bool // a later digest already covered the period: nothing to do
	Sent    int  // messages handed to the mailer by this run
}

// Handle is the job handler for KindDigest. The period ends at the time the
// job was due (the scheduler's Due payload), not when it runs.
func (d *Digester) Handle(ctx context.Context, j Job) error {
	var p Due
	if err := json.Unmarshal(j.Payload, &p); err != nil {
		return Permanent(fmt.Errorf("digest: payload: %w", err))
	}
	end, err := time.Parse(store.TimeLayout, p.Due)
	if err != nil {
		return Permanent(fmt.Errorf("digest: payload due %q: %w", p.Due, err))
	}
	_, err = d.Run(ctx, end)
	return err
}

// Run makes the daily digest for the period ending at end, if it does not
// exist yet, and delivers it unless it was delivered already.
//
// A digest with nothing new is still sent, with the capture status: a quiet
// day then looks different from a digest that failed.
func (d *Digester) Run(ctx context.Context, end time.Time) (DigestResult, error) {
	var res DigestResult
	dg, created, err := d.create(ctx, end)
	if errors.Is(err, store.ErrDigestCovered) {
		d.logf("digest: period ending %s skipped: a later digest covers it", end.UTC().Format(store.TimeLayout))
		res.Covered = true
		return res, nil
	}
	if err != nil {
		return res, fmt.Errorf("digest: %w", err)
	}
	res.Digest, res.Created = dg, created
	if dg.DeliveredAt != "" {
		return res, nil
	}

	people, err := d.Store.People(ctx)
	if err != nil {
		return res, fmt.Errorf("digest: %w", err)
	}
	subject := DigestSubject(dg, d.Zone)
	var errs []error
	recipients := 0
	for _, p := range people {
		if p.Disabled {
			continue
		}
		recipients++
		err := d.Mailer.Send(ctx, mail.Message{
			To:             p.Email,
			Subject:        subject,
			Text:           dg.BodyMD,
			IdempotencyKey: DigestKey(dg.Kind, dg.PeriodEnd, p.Email),
		})
		if err != nil {
			// The name, not the address: this error goes to jobs.last_error.
			errs = append(errs, fmt.Errorf("to %s: %w", p.Name, err))
			continue
		}
		res.Sent++
	}
	if err := errors.Join(errs...); err != nil {
		return res, fmt.Errorf("digest %d: sent %d of %d: %w", dg.ID, res.Sent, recipients, err)
	}
	now := d.now()
	if _, err := d.Store.MarkDigestDelivered(ctx, dg.ID, now, recipients); err != nil {
		return res, fmt.Errorf("digest: %w", err)
	}
	res.Digest.DeliveredAt = now.UTC().Format(store.TimeLayout)
	d.logf("digest: %d (%s, period ending %s) delivered to %d people, %d entries",
		dg.ID, dg.Kind, dg.PeriodEnd, recipients, len(dg.EntryIDs))
	return res, nil
}

// errDigestInputChanged is a Render's refusal when the period's entries or
// capture status changed between PeekDigest and CreateDigest, for example an
// entry withdrawn while the LLM wrote about it.
var errDigestInputChanged = errors.New("digest: the period's entries changed while the digest was written")

// create returns the stored digest for the period ending at end, making it
// if needed. It is the step before any mail goes out.
func (d *Digester) create(ctx context.Context, end time.Time) (store.Digest, bool, error) {
	nd := store.NewDigest{
		Kind:        store.DigestDaily,
		End:         end,
		FirstPeriod: DigestFirstPeriod,
		Synthesis:   DigestSynthesis,
		Render:      func(in store.DigestInput) (string, error) { return RenderDigest(in, d.Zone), nil },
	}
	if d.Write == nil {
		return d.Store.CreateDigest(ctx, nd)
	}

	// A stored digest is sent as stored, LLM or template: never written
	// again, so a retry spends nothing and sends the same text.
	dg, err := d.Store.DigestByEnd(ctx, nd.Kind, end)
	if err == nil {
		return dg, false, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return store.Digest{}, false, err
	}
	in, err := d.Store.PeekDigest(ctx, nd)
	if err != nil {
		return store.Digest{}, false, err
	}
	body, werr := d.Write(ctx, in)
	if ctx.Err() != nil {
		// Shutdown or the job's timeout: store nothing, and let the queue
		// release or retry the job.
		return store.Digest{}, false, fmt.Errorf("digest: write: %w", ctx.Err())
	}
	if werr == nil && strings.TrimSpace(body) == "" {
		werr = errors.New("digest: the LLM digest is empty")
	}
	if werr == nil {
		written := nd
		written.Synthesis = DigestSynthesisLLM
		written.Render = func(now store.DigestInput) (string, error) {
			if !reflect.DeepEqual(now, in) {
				return "", errDigestInputChanged
			}
			return body, nil
		}
		dg, created, err := d.Store.CreateDigest(ctx, written)
		if !errors.Is(err, errDigestInputChanged) {
			return dg, created, err
		}
		werr = errDigestInputChanged
	}

	reason := fallbackReason(werr)
	d.logf("digest: period ending %s: sending the template, labelled, instead of the LLM digest: %v",
		end.UTC().Format(store.TimeLayout), werr)
	nd.Render = func(in store.DigestInput) (string, error) { return RenderFallbackDigest(in, d.Zone, reason), nil }
	return d.Store.CreateDigest(ctx, nd)
}

// fallbackReason says, in the digest itself, why the template was sent. It is
// fixed text: the digest goes to everyone, and an error's detail is for the
// log.
func fallbackReason(err error) string {
	switch {
	case errors.Is(err, llm.ErrCapReached):
		return "the daily LLM token cap was reached"
	case errors.Is(err, llm.ErrNotConfigured), errors.Is(err, llm.ErrNoModel):
		return "no LLM is configured for it"
	case errors.Is(err, errDigestInputChanged):
		return "entries changed while it was being written"
	}
	return "the LLM call failed"
}

// DigestKey is the Idempotency-Key for one recipient's copy of a digest:
// the digest's kind and period end, and a hash of the address, so the key
// that Resend stores names no one.
func DigestKey(kind, periodEnd, email string) string {
	h := sha256.Sum256([]byte(strings.ToLower(email)))
	return "nomiso-digest/" + kind + "/" + periodEnd + "/" + hex.EncodeToString(h[:8])
}

// DigestSubject is the subject line. It depends only on the stored digest,
// so a retry sends exactly the same message.
func DigestSubject(dg store.Digest, loc *time.Location) string {
	s := "Nōmiso digest, " + digestDate(dg.PeriodEnd, loc)
	if len(dg.EntryIDs) == 0 {
		s += ": nothing new"
	}
	return s
}

func digestDate(ts string, loc *time.Location) string {
	t, err := time.Parse(store.TimeLayout, ts)
	if err != nil {
		return ts
	}
	return t.In(loc).Format("Mon 2 Jan 2006")
}

// kindRank orders entries within a person's section: decisions first.
var kindRank = map[string]int{"decision": 0, "finding": 1, "experiment": 2, "hypothesis": 3, "question": 4}

func kindLabel(e store.DigestEntry) string {
	switch e.Kind {
	case "decision":
		// PRD 6: a decision is proposed until a founder confirms it.
		if e.Confirmed {
			return "Decision, confirmed"
		}
		return "Proposed decision"
	case "question":
		if e.Resolved {
			return "Question, resolved"
		}
		return "Question"
	case "finding":
		return "Finding"
	case "experiment":
		return "Experiment"
	case "hypothesis":
		return "Hypothesis"
	}
	return e.Kind
}

var evidenceLabel = map[string]string{
	"ai_suggestion":  "AI suggestion",
	"external_claim": "external claim",
	"observation":    "observation",
	"tested":         "tested",
}

// RenderDigest writes the template digest as plain text that is also valid
// Markdown: the entries shared in the period, grouped by author with each
// line citing its entry id, then each enabled person's capture status. It
// shows an entry's title and the start of its body, never its detail, and
// nothing from a capture but its source and time.
func RenderDigest(in store.DigestInput, loc *time.Location) string {
	return renderTemplate(in, loc, "")
}

// RenderFallbackDigest is the template digest sent in place of the LLM
// digest, with a line that says so and why (PRD 14: "labelled as such").
func RenderFallbackDigest(in store.DigestInput, loc *time.Location, reason string) string {
	return renderTemplate(in, loc, reason)
}

func renderTemplate(in store.DigestInput, loc *time.Location, fallback string) string {
	var b strings.Builder
	end := in.End.In(loc)
	fmt.Fprintf(&b, "Nōmiso daily digest for %s\n", end.Format("Mon 2 Jan 2006"))
	fmt.Fprintf(&b, "Entries shared from %s to %s, India time.\n",
		in.Start.In(loc).Format("Mon 2 Jan 15:04"), end.Format("Mon 2 Jan 15:04"))
	b.WriteString("This is the template digest: a plain list of what was shared, with no summary.\n")
	if fallback != "" {
		fmt.Fprintf(&b, "It replaces today's written digest, which was not made: %s.\n", fallback)
	}
	b.WriteString("\n")

	if len(in.Entries) == 0 {
		b.WriteString("Nothing new was shared in this period.\n")
	} else {
		var authors []string
		byAuthor := map[string][]store.DigestEntry{}
		for _, e := range in.Entries {
			if _, ok := byAuthor[e.Author]; !ok {
				authors = append(authors, e.Author)
			}
			byAuthor[e.Author] = append(byAuthor[e.Author], e)
		}
		sort.Strings(authors)
		fmt.Fprintf(&b, "%s from %s.\n", plural(len(in.Entries), "entry", "entries"),
			plural(len(authors), "person", "people"))
		for _, a := range authors {
			es := byAuthor[a]
			sort.SliceStable(es, func(i, j int) bool { return kindRank[es[i].Kind] < kindRank[es[j].Kind] })
			fmt.Fprintf(&b, "\n## %s, %s\n\n", a, plural(len(es), "entry", "entries"))
			for _, e := range es {
				ev := evidenceLabel[e.Evidence]
				if ev == "" {
					ev = e.Evidence
				}
				fmt.Fprintf(&b, "- [#%d] %s (%s): %s\n", e.ID, kindLabel(e), ev, oneLine(e.Title, 0))
				if body := oneLine(e.Body, digestBodyRunes); body != "" {
					fmt.Fprintf(&b, "  %s\n", body)
				}
			}
		}
	}

	b.WriteString("\n## Capture status\n\n")
	if len(in.Captures) == 0 {
		b.WriteString("No one is registered.\n")
	}
	for _, cs := range in.Captures {
		fmt.Fprintf(&b, "- %s: %s\n", cs.Person, captureLine(cs, in.Start, loc))
	}
	b.WriteString("\n[#n] is a Nōmiso entry id. Only shared entries are listed; drafts never are.\n")
	return b.String()
}

// captureLine says when a person's captures last arrived. With none in the
// period it says "no captures received since", never "no activity" (PRD 8
// and 13): a quiet capture pipeline is not a quiet person.
func captureLine(cs store.CaptureStatus, start time.Time, loc *time.Location) string {
	if len(cs.Sources) == 0 {
		return "no captures received yet"
	}
	var last time.Time
	parts := make([]string, 0, len(cs.Sources))
	for _, s := range cs.Sources {
		t, err := time.Parse(store.TimeLayout, s.Last)
		if err != nil {
			continue
		}
		if t.After(last) {
			last = t
		}
		parts = append(parts, s.Source+" "+t.In(loc).Format("2 Jan 15:04"))
	}
	per := "last per source: " + strings.Join(parts, ", ")
	if last.Before(start) {
		return "no captures received since " + last.In(loc).Format("2 Jan 15:04") + "; " + per
	}
	return "captures received; " + per
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// oneLine puts s on one line: format characters (unicode.Cf, such as the
// bidi override U+202E that would make the text after it read backwards)
// and invalid bytes dropped, control characters and runs of white space made
// one space. With limit > 0 it keeps at most limit runes and marks a cut
// with an ellipsis.
func oneLine(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if limit > 0 && utf8.RuneCountInString(s) > limit {
		r := []rune(s)
		s = strings.TrimRight(string(r[:limit]), " ") + "…"
	}
	return s
}
