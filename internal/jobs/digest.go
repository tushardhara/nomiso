package jobs

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tushardhara/nomiso/internal/org"
	"github.com/tushardhara/nomiso/internal/store"
)

// KindDigest, KindMeetingBrief and KindCorrection are the retired jobs that
// emailed the daily digest, the meeting brief (PRD 14) and a correction
// notice. nomisod no longer runs them and retires any left queued at
// start-up (docs/PRD-oss.md section 4). Digests and briefs stored before
// then stay, with digests.kind 'daily' (store.DigestDaily) or 'meeting'
// (store.DigestMeeting), and a withdrawal still renders them again
// (CorrectedDigestRender).
const (
	KindDigest       = "digest"
	KindMeetingBrief = "meeting_brief"
	KindCorrection   = store.CorrectionJobKind
)

// MeetingBriefLead is how long before its meeting a brief's period ended
// (PRD 14: "30 minutes before each configured meeting"). A stored brief is
// named by the meeting it was for.
const MeetingBriefLead = 30 * time.Minute

// DigestSynthesis is digests.synthesis for the template (PRD 6), and what
// prepare_meeting's brief is. Stored digests written by the LLM before it
// was retired say "llm".
const DigestSynthesis = "template"

// digestBodyRunes caps how much of an entry's body the template quotes.
const digestBodyRunes = 200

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

// CorrectedNote labels a digest or brief whose stored copy was made again
// after an entry it listed or cited was withdrawn (PRD 10.5 step 4).
const CorrectedNote = "Corrected: this copy was made again, as the template, after an entry it listed or cited was withdrawn by its author."

// CorrectedDigestRender is how the store renders a stored digest or brief
// again when an entry in it is withdrawn (store.WithDigestRender): the
// template for its period, from what is shared now, labelled CorrectedNote.
func CorrectedDigestRender(loc *time.Location) func(store.DigestInput) string {
	return func(in store.DigestInput) string { return renderTemplate(in, loc, CorrectedNote) }
}

// renderTemplate writes the template digest or brief, by in.Kind, as plain
// text that is also valid Markdown, with note under the heading. The daily
// digest is the entries shared in the period, grouped by author with each
// line citing its entry id, then each enabled person's capture status; the
// meeting brief is renderBrief's. It shows an entry's title and the start
// of its body, never its detail, and nothing from a capture but its source
// and time.
func renderTemplate(in store.DigestInput, loc *time.Location, note string) string {
	if in.Kind == store.DigestMeeting {
		return renderBrief(in, loc, briefHeading(in.End, loc), note)
	}
	var b strings.Builder
	end := in.End.In(loc)
	fmt.Fprintf(&b, "Nōmiso daily digest for %s\n", end.Format("Mon 2 Jan 2006"))
	writePeriod(&b, in, loc)
	b.WriteString("This is the template digest: a plain list of what was shared, with no summary.\n")
	if note != "" {
		b.WriteString(note + "\n")
	}
	b.WriteString("\n")
	writeByAuthor(&b, in.Entries, "## ")
	writeCaptureStatus(&b, in, loc)
	b.WriteString("\n[#n] is a Nōmiso entry id. Only shared entries are listed; drafts never are.\n")
	return b.String()
}

func writePeriod(b *strings.Builder, in store.DigestInput, loc *time.Location) {
	fmt.Fprintf(b, "Entries shared from %s to %s, %s.\n",
		in.Start.In(loc).Format("Mon 2 Jan 15:04"), in.End.In(loc).Format("Mon 2 Jan 15:04"), org.ZoneLabel(loc))
}

// writeByAuthor lists entries grouped by author, decisions first, each
// heading starting with level.
func writeByAuthor(b *strings.Builder, entries []store.DigestEntry, level string) {
	if len(entries) == 0 {
		b.WriteString("Nothing new was shared in this period.\n")
		return
	}
	var authors []string
	byAuthor := map[string][]store.DigestEntry{}
	for _, e := range entries {
		if _, ok := byAuthor[e.Author]; !ok {
			authors = append(authors, e.Author)
		}
		byAuthor[e.Author] = append(byAuthor[e.Author], e)
	}
	sort.Strings(authors)
	fmt.Fprintf(b, "%s from %s.\n", plural(len(entries), "entry", "entries"),
		plural(len(authors), "person", "people"))
	for _, a := range authors {
		es := byAuthor[a]
		sort.SliceStable(es, func(i, j int) bool { return kindRank[es[i].Kind] < kindRank[es[j].Kind] })
		fmt.Fprintf(b, "\n%s%s, %s\n\n", level, a, plural(len(es), "entry", "entries"))
		for _, e := range es {
			fmt.Fprintf(b, "- [#%d] %s (%s): %s\n", e.ID, kindLabel(e), evidence(e), oneLine(e.Title, 0))
			if body := oneLine(e.Body, digestBodyRunes); body != "" {
				fmt.Fprintf(b, "  %s\n", body)
			}
		}
	}
}

func evidence(e store.DigestEntry) string {
	if ev := evidenceLabel[e.Evidence]; ev != "" {
		return ev
	}
	return e.Evidence
}

func writeCaptureStatus(b *strings.Builder, in store.DigestInput, loc *time.Location) {
	b.WriteString("\n## Capture status\n\n")
	if len(in.Captures) == 0 {
		b.WriteString("No one is registered.\n")
	}
	for _, cs := range in.Captures {
		fmt.Fprintf(b, "- %s: %s\n", cs.Person, captureLine(cs, in.Start, loc))
	}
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

// DigestName names a stored digest or brief as its email did: "the digest
// of Mon 7 Dec 2026", "the meeting brief for Thu 10 Dec 2026, 16:00".
func DigestName(d store.DigestRef, loc *time.Location) string {
	if d.Kind == store.DigestMeeting {
		return "the meeting brief for " + meetingDate(d.PeriodEnd, loc)
	}
	return "the digest of " + digestDate(d.PeriodEnd, loc)
}

func digestDate(ts string, loc *time.Location) string {
	t, err := time.Parse(store.TimeLayout, ts)
	if err != nil {
		return ts
	}
	return t.In(loc).Format("Mon 2 Jan 2006")
}

// meetingDate is the start of the meeting a brief ending at ts was made for.
func meetingDate(ts string, loc *time.Location) string {
	t, err := time.Parse(store.TimeLayout, ts)
	if err != nil {
		return ts
	}
	return t.Add(MeetingBriefLead).In(loc).Format("Mon 2 Jan 2006, 15:04")
}
