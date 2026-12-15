package jobs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tushardhara/nomiso/internal/org"
	"github.com/tushardhara/nomiso/internal/store"
)

// EnvMeetings lists the team's meetings, each a weekday and a 24-hour time in
// TeamZone, separated by commas: "mon 10:00, thu 16:00". The brief for each
// is emailed MeetingBriefLead before it (PRD 14). Empty: no brief is
// emailed, and prepare_meeting builds one when asked. The days and times are
// PRD 19 question 4, still open.
const EnvMeetings = "NOMISO_MEETINGS"

// Meeting is one weekly meeting, in TeamZone.
type Meeting struct {
	Day          time.Weekday
	Hour, Minute int
}

// Meetings is the team's weekly meetings, in the order configured.
type Meetings []Meeting

var weekdays = map[string]time.Weekday{
	"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday,
	"thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday,
}

// ParseMeetings reads EnvMeetings. Each meeting is a day, as its first three
// letters or in full (any case), and a time from 00:00 to 23:59. White space
// or nothing at all is no meetings; anything else that does not parse is an
// error, so a typo stops start-up instead of silently sending no brief.
func ParseMeetings(s string) (Meetings, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var ms Meetings
	for _, item := range strings.Split(s, ",") {
		f := strings.Fields(item)
		if len(f) != 2 {
			return nil, fmt.Errorf("jobs: %s: %q is not a day and a time, like \"mon 10:00\"", EnvMeetings, strings.TrimSpace(item))
		}
		day := strings.ToLower(f[0])
		wd, ok := weekdays[day]
		if !ok && len(day) > 3 {
			wd, ok = weekdays[day[:3]]
			ok = ok && strings.EqualFold(wd.String(), day)
		}
		if !ok {
			return nil, fmt.Errorf("jobs: %s: %q is not a day of the week", EnvMeetings, f[0])
		}
		h, m, ok := parseClock(f[1])
		if !ok {
			return nil, fmt.Errorf("jobs: %s: %q is not a time from 00:00 to 23:59", EnvMeetings, f[1])
		}
		mt := Meeting{Day: wd, Hour: h, Minute: m}
		if slices.Contains(ms, mt) {
			return nil, fmt.Errorf("jobs: %s: %s is listed twice", EnvMeetings, mt)
		}
		ms = append(ms, mt)
	}
	return ms, nil
}

func parseClock(s string) (int, int, bool) {
	hh, mm, ok := strings.Cut(s, ":")
	if !ok || len(hh) < 1 || len(hh) > 2 || len(mm) != 2 {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(hh)
	m, err2 := strconv.Atoi(mm)
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

func (m Meeting) String() string {
	return fmt.Sprintf("%s %02d:%02d", strings.ToLower(m.Day.String()[:3]), m.Hour, m.Minute)
}

// String lists the meetings as EnvMeetings takes them.
func (ms Meetings) String() string {
	parts := make([]string, len(ms))
	for i, m := range ms {
		parts[i] = m.String()
	}
	return strings.Join(parts, ", ")
}

// lastStart is the latest start of m at or before t.
func (m Meeting) lastStart(t time.Time, loc *time.Location) time.Time {
	n := t.In(loc)
	back := (int(n.Weekday()) - int(m.Day) + 7) % 7
	s := time.Date(n.Year(), n.Month(), n.Day()-back, m.Hour, m.Minute, 0, 0, loc)
	if s.After(t) {
		s = s.AddDate(0, 0, -7)
	}
	return s
}

// Schedule is due MeetingBriefLead before each meeting, in loc (TeamZone).
// Do not call it for no meetings: there is nothing to schedule.
func (ms Meetings) Schedule(loc *time.Location) Schedule {
	return Schedule{Kind: KindMeetingBrief, Last: func(now time.Time) time.Time {
		var last time.Time
		for _, m := range ms {
			due := m.lastStart(now.Add(MeetingBriefLead), loc).Add(-MeetingBriefLead)
			if due.After(last) {
				last = due
			}
		}
		return last
	}}
}

// Next is the first meeting start at or after now, if any is configured.
func (ms Meetings) Next(now time.Time, loc *time.Location) (time.Time, bool) {
	var next time.Time
	for _, m := range ms {
		s := m.lastStart(now, loc)
		if s.Before(now) {
			s = s.AddDate(0, 0, 7)
		}
		if next.IsZero() || s.Before(next) {
			next = s
		}
	}
	return next, !next.IsZero()
}

// MeetingBriefFresh is how long after its period end a stored brief is still
// the brief for "the meeting now": its MeetingBriefLead before the meeting,
// then 2 hours 30 minutes of meeting. After that, prepare_meeting builds a
// brief for the next meeting.
const MeetingBriefFresh = 3 * time.Hour

// PreparedBrief is what prepare_meeting returns.
type PreparedBrief struct {
	Body string
	// Stored: the brief emailed for the meeting now (or about to start).
	// Otherwise the template was built for this call and stored nowhere.
	Stored bool
	// Rebuilt: the emailed brief cites an entry that is no longer shared,
	// so the template was built again for its period instead.
	Rebuilt                bool
	Synthesis              string // llm or template
	PeriodStart, PeriodEnd time.Time
	// Meeting is the meeting the brief is for; zero for a brief built
	// between meetings with none configured.
	Meeting  time.Time
	EntryIDs []int64 // every entry the brief shows or cites, ascending
}

// PrepareMeeting returns the brief for the meeting now or next (PRD 8
// prepare_meeting, PRD 14). It makes no LLM call and writes nothing:
//
//   - If the latest stored brief is fresh (MeetingBriefFresh) and every
//     entry it lists or cites is still shared, it is returned as emailed.
//   - If it is fresh but cites an entry withdrawn (or otherwise no longer
//     shared) since, the template is built again for its period, from what
//     is shared now.
//   - Otherwise the template is built for the period since the latest
//     brief's end (MeetingFirstPeriod back if there is none) to now.
//
// The template reads shared entries only (store.PeekDigest), never a draft
// or a withdrawn entry, whoever asks. Nothing is stored, so the next brief
// by email still covers everything since the previous one.
func PrepareMeeting(ctx context.Context, st *store.Store, ms Meetings, loc *time.Location, now time.Time) (PreparedBrief, error) {
	var pb PreparedBrief
	end := now
	latest, err := st.LatestDigest(ctx, store.DigestMeeting)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return pb, fmt.Errorf("prepare meeting: %w", err)
	default:
		start, err1 := time.Parse(store.TimeLayout, latest.PeriodStart)
		stored, err2 := time.Parse(store.TimeLayout, latest.PeriodEnd)
		if err := errors.Join(err1, err2); err != nil {
			return pb, fmt.Errorf("prepare meeting: brief %d: %w", latest.ID, err)
		}
		if now.Before(stored.Add(MeetingBriefFresh)) {
			// entry_ids holds every entry the brief lists or cites
			// (store.CreateDigest); a written brief's citations were
			// checked against that same set.
			ok, err := st.AllShared(ctx, latest.EntryIDs)
			if err != nil {
				return pb, fmt.Errorf("prepare meeting: %w", err)
			}
			pb.Meeting = stored.Add(MeetingBriefLead)
			if ok {
				pb.Body, pb.Stored, pb.Synthesis = latest.BodyMD, true, latest.Synthesis
				pb.PeriodStart, pb.PeriodEnd, pb.EntryIDs = start, stored, latest.EntryIDs
				return pb, nil
			}
			pb.Rebuilt, end = true, stored
		}
	}

	in, err := st.PeekDigest(ctx, store.NewDigest{Kind: store.DigestMeeting, End: end, FirstPeriod: MeetingFirstPeriod})
	if err != nil {
		return pb, fmt.Errorf("prepare meeting: %w", err)
	}
	var heading, note string
	switch {
	case pb.Rebuilt:
		heading = briefHeading(end, loc)
		note = "Built again on request: the emailed brief cited an entry that has been withdrawn since."
	default:
		heading = "Nōmiso meeting brief, made on request at " + now.In(loc).Format("Mon 2 Jan 2006, 15:04") + " " + org.ZoneLabel(loc)
		if next, ok := ms.Next(now, loc); ok {
			pb.Meeting = next
			note = "Next meeting: " + next.In(loc).Format("Mon 2 Jan 2006, 15:04") + "."
		} else {
			note = "No meeting times are configured."
		}
	}
	pb.Body = renderBrief(in, loc, heading, "", note)
	pb.Synthesis, pb.PeriodStart, pb.PeriodEnd = DigestSynthesis, in.Start, in.End
	pb.EntryIDs = briefEntryIDs(in, pb.Body)
	return pb, nil
}

// briefEntryIDs is every entry a template brief shows or cites, as
// store.CreateDigest would record it.
func briefEntryIDs(in store.DigestInput, body string) []int64 {
	ids := []int64{}
	for _, e := range in.Entries {
		ids = append(ids, e.ID)
	}
	for _, id := range store.CitedIDs(body) {
		if in.Cites(id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// briefHeading is the first line of the brief for the meeting a brief
// period ending at end is for.
func briefHeading(end time.Time, loc *time.Location) string {
	return "Nōmiso meeting brief for the meeting on " + end.Add(MeetingBriefLead).In(loc).Format("Mon 2 Jan 2006, 15:04") +
		" " + org.ZoneLabel(loc)
}

// renderBrief writes the template meeting brief (PRD 14's seven parts that
// need no judgement): a proposed agenda of the parts that have something in
// them, decisions needed, contradictions and duplicate work, assumptions that
// changed (supersessions), blocked threads, open questions, progress by
// person, the review's insights and the capture status. Every line cites
// its entries. Like the daily template it shows titles and the start of
// bodies, never detail.
func renderBrief(in store.DigestInput, loc *time.Location, heading, fallback, note string) string {
	var b strings.Builder
	b.WriteString(heading + "\n")
	writePeriod(&b, in, loc)
	b.WriteString("This is the template brief: plain lists of what was shared, with no summary. " +
		"Links and insights are proposals until someone confirms them.\n")
	if fallback != "" {
		fmt.Fprintf(&b, "It replaces the written brief, which was not made: %s.\n", fallback)
	}
	if note != "" {
		b.WriteString(note + "\n")
	}

	byID := map[int64]store.DigestEntry{}
	for _, e := range slices.Concat(in.Entries, in.Context) {
		byID[e.ID] = e
	}
	var decisions, questions []store.DigestEntry
	for _, e := range in.Entries {
		switch {
		case e.Kind == "decision" && !e.Confirmed:
			decisions = append(decisions, e)
		case e.Kind == "question" && !e.Resolved:
			questions = append(questions, e)
		}
	}
	var conflicts, changed []store.DigestLink
	for _, l := range in.Links {
		if l.Relation == store.RelSupersedes {
			changed = append(changed, l)
		} else {
			conflicts = append(conflicts, l)
		}
	}
	var blocked []store.DigestThread
	for _, t := range in.Threads {
		if t.State == "blocked" {
			blocked = append(blocked, t)
		}
	}

	b.WriteString("\n## Proposed agenda\n\n")
	var agenda []string
	for _, a := range []struct {
		n    int
		what string
	}{
		{len(decisions), "Decisions needed"}, {len(conflicts), "Contradictions and duplicate work"},
		{len(changed), "Assumptions that changed"}, {len(blocked), "Blocked threads"}, {len(questions), "Open questions"},
	} {
		if a.n > 0 {
			agenda = append(agenda, fmt.Sprintf("%s (%d)", a.what, a.n))
		}
	}
	agenda = append(agenda, fmt.Sprintf("Progress by person (%s)", plural(len(in.Entries), "entry", "entries")))
	for i, a := range agenda {
		fmt.Fprintf(&b, "%d. %s\n", i+1, a)
	}

	b.WriteString("\n## Decisions needed\n\n")
	if len(decisions) == 0 {
		b.WriteString("No proposed decision was shared in this period.\n")
	}
	for _, e := range decisions {
		fmt.Fprintf(&b, "- [#%d] Proposed decision by %s (%s): %s\n", e.ID, e.Author, evidence(e), oneLine(e.Title, 0))
	}

	writeLinks := func(heading, none string, ls []store.DigestLink) {
		fmt.Fprintf(&b, "\n## %s\n\n", heading)
		if len(ls) == 0 {
			b.WriteString(none + "\n")
		}
		for _, l := range ls {
			fmt.Fprintf(&b, "- [#%d] %s [#%d] (%s): %s / %s\n", l.From, l.Relation, l.To, linkState(l),
				oneLine(byID[l.From].Title, 80), oneLine(byID[l.To].Title, 80))
			if note := oneLine(l.Note, 0); note != "" {
				fmt.Fprintf(&b, "  %s\n", note)
			}
		}
	}
	writeLinks("Contradictions and duplicate work", "None found in this period.", conflicts)
	writeLinks("Assumptions that changed", "No finding was replaced in this period.", changed)

	b.WriteString("\n## Blocked threads\n\n")
	if len(blocked) == 0 {
		b.WriteString("No thread is marked blocked.\n")
	}
	for _, t := range blocked {
		fmt.Fprintf(&b, "- Thread %d, %s", t.ID, oneLine(t.Title, 0))
		if len(t.EntryIDs) > 0 {
			fmt.Fprintf(&b, ": new in this period %s", citeList(t.EntryIDs))
		}
		b.WriteString("\n")
	}

	b.WriteString("\n## Open questions\n\n")
	if len(questions) == 0 {
		b.WriteString("No open question was shared in this period.\n")
	}
	for _, e := range questions {
		fmt.Fprintf(&b, "- [#%d] Question by %s: %s\n", e.ID, e.Author, oneLine(e.Title, 0))
	}

	b.WriteString("\n## Progress by person\n\n")
	writeByAuthor(&b, in.Entries, "### ")

	if len(in.Insights) > 0 {
		b.WriteString("\n## Insights from the nightly review (proposals)\n\n")
		for _, ins := range in.Insights {
			fmt.Fprintf(&b, "- %s: %s %s\n", insightLabel(ins.Kind), oneLine(ins.Body, 0), citeList(ins.EntryIDs))
		}
	}

	writeCaptureStatus(&b, in, loc)
	b.WriteString("\n[#n] is a Nōmiso entry id. Only shared entries are listed; drafts never are.\n")
	return b.String()
}

func linkState(l store.DigestLink) string {
	switch {
	case l.State == store.LinkConfirmed:
		return "confirmed"
	case l.Origin == store.OriginAI:
		return "proposed by the AI"
	}
	return "proposed"
}

func insightLabel(kind string) string {
	if kind == "" {
		return kind
	}
	return strings.ToUpper(kind[:1]) + kind[1:]
}
