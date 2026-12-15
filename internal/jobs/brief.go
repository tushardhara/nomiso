package jobs

import (
	"context"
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

// shortcut: nomisod no longer runs it (docs/PRD-oss.md section 4); only
// `nomisod admin eval` does, on a scratch database with a fake mailer.
// Remove it once the eval scores prepare_meeting instead.
//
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

// MeetingBriefFresh is how long after its period end a stored brief was
// still the brief for "the meeting now": its MeetingBriefLead before the
// meeting, then 2 hours 30 minutes of meeting.
const MeetingBriefFresh = 3 * time.Hour

// meetingInProgress is how long after its start a meeting is still the
// meeting now, for prepare_meeting.
const meetingInProgress = MeetingBriefFresh - MeetingBriefLead

// prepare_meeting's look-back (open-source PRD section 4).
const (
	// DefaultBriefDays is the period with no meetings configured and no
	// days asked for.
	DefaultBriefDays = 7
	// MaxBriefDays bounds a period asked for in days.
	MaxBriefDays = 31
	// MaxBriefEntries bounds the entries a brief lists: past it the period
	// starts later, at the oldest entry kept, and the brief says so.
	MaxBriefEntries = 150
)

// Where a prepared brief's period starts.
const (
	BriefSinceMeeting = "previous_meeting"
	BriefSinceDays    = "days"
	BriefSinceDefault = "default"
)

// PreparedBrief is what prepare_meeting returns.
type PreparedBrief struct {
	Body                   string
	Synthesis              string // always DigestSynthesis: no LLM call
	PeriodStart, PeriodEnd time.Time
	// Since is how PeriodStart was chosen: BriefSinceMeeting,
	// BriefSinceDays or BriefSinceDefault. Days is the days asked for,
	// once bounded.
	Since string
	Days  int
	// Meeting is the meeting the brief is for: one under way, else the
	// next; zero with none configured.
	Meeting time.Time
	// Truncated names what the brief had to leave out: "entries" (the
	// period starts later than asked, see MaxBriefEntries), "threads",
	// "links" or "insights" (each capped).
	Truncated []string
	EntryIDs  []int64 // every entry the brief shows or cites, ascending
}

// PrepareMeeting builds the brief for the meeting under way or next, at now
// (open-source PRD section 4): the template brief of what the team shared
// in a period ending now. The period starts days back if days > 0 (at most
// MaxBriefDays); else at the configured meeting before the one the brief is
// for; else DefaultBriefDays back. It lists at most MaxBriefEntries entries,
// the newest.
//
// It makes no LLM call and writes nothing. It reads shared entries only,
// never a draft or a withdrawn entry, whoever asks. Briefs emailed before
// nomiso stopped sending them are not returned: they would read as new.
func PrepareMeeting(ctx context.Context, st *store.Store, ms Meetings, loc *time.Location, now time.Time, days int) (PreparedBrief, error) {
	pb := PreparedBrief{Synthesis: DigestSynthesis, PeriodEnd: now}
	pb.Meeting = ms.current(now, loc)
	var note string
	switch {
	case !pb.Meeting.IsZero() && now.Sub(pb.Meeting) < meetingInProgress:
		note = "Meeting now: started " + pb.Meeting.In(loc).Format("Mon 2 Jan 2006, 15:04") + "."
	default:
		pb.Meeting, _ = ms.Next(now, loc)
		note = "No meeting times are configured."
		if !pb.Meeting.IsZero() {
			note = "Next meeting: " + pb.Meeting.In(loc).Format("Mon 2 Jan 2006, 15:04") + "."
		}
	}
	switch {
	case days > 0:
		pb.Since, pb.Days = BriefSinceDays, min(days, MaxBriefDays)
		pb.PeriodStart = now.In(loc).AddDate(0, 0, -pb.Days)
	case !pb.Meeting.IsZero():
		pb.Since, pb.PeriodStart = BriefSinceMeeting, ms.before(pb.Meeting, loc)
	default:
		pb.Since, pb.Days = BriefSinceDefault, DefaultBriefDays
		pb.PeriodStart = now.In(loc).AddDate(0, 0, -DefaultBriefDays)
	}
	if from, cut, err := st.NewestSharedFrom(ctx, pb.PeriodStart, now, MaxBriefEntries); err != nil {
		return PreparedBrief{}, fmt.Errorf("prepare meeting: %w", err)
	} else if cut {
		pb.PeriodStart = from
		pb.Truncated = append(pb.Truncated, "entries")
		note += fmt.Sprintf(" Only the newest %d entries fit, so the period starts later than asked.", MaxBriefEntries)
	}
	in, err := st.PeriodInput(ctx, store.DigestMeeting, pb.PeriodStart, now)
	if err != nil {
		return PreparedBrief{}, fmt.Errorf("prepare meeting: %w", err)
	}
	pb.Truncated = append(pb.Truncated, in.Capped()...)
	heading := "Nōmiso meeting brief, made on request at " + now.In(loc).Format("Mon 2 Jan 2006, 15:04") + " " + org.ZoneLabel(loc)
	pb.Body = renderBrief(in, loc, heading, "", note)
	pb.PeriodStart, pb.PeriodEnd = in.Start, in.End
	pb.EntryIDs = briefEntryIDs(in, pb.Body)
	return pb, nil
}

// current is the latest meeting start at or before now; zero with no
// meetings.
func (ms Meetings) current(now time.Time, loc *time.Location) time.Time {
	var cur time.Time
	for _, m := range ms {
		if s := m.lastStart(now, loc); s.After(cur) {
			cur = s
		}
	}
	return cur
}

// before is the latest meeting start strictly before t. Weekdays step back
// by calendar, so a daylight saving change between meetings does not move
// it.
func (ms Meetings) before(t time.Time, loc *time.Location) time.Time {
	return ms.current(t.Add(-time.Nanosecond), loc)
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
