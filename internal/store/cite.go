package store

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A thread's understanding, as job refresh renders it (PRD 7.2): "## "
// headings, and one sentence per line as a list item ending in its
// citations, like
//
//	## What the load tests show
//	- Two tested load tests disagree on concurrent writers. [#30, #39]
//
// so the server can read the citations back: job refresh to check them and
// to drop sentences that cite an entry no longer shared, withdrawal (PRD
// 10.5) to take a withdrawn entry's sentences out of the understanding and
// of every stored revision. The parser lives here, and job refresh uses it,
// so the two cannot read the format differently.
var sentenceLine = regexp.MustCompile(`^- (.+) \[(#\d+(?:, #\d+)*)\]$`)

// ParseSentence reads one rendered sentence line: its text and the entry ids
// it cites. ok is false for any other line (a heading, a blank line, free
// text).
func ParseSentence(line string) (text string, cites []int64, ok bool) {
	m := sentenceLine.FindStringSubmatch(line)
	if m == nil {
		return "", nil, false
	}
	for _, c := range strings.Split(m[2], ", ") {
		id, err := strconv.ParseInt(strings.TrimPrefix(c, "#"), 10, 64)
		if err != nil {
			return "", nil, false
		}
		cites = append(cites, id)
	}
	return m[1], cites, true
}

// ScrubUnderstanding keeps the sentences of md whose citations are all kept,
// and the headings with a sentence left under them. A sentence citing an
// entry not kept goes whole, since its words may come from that entry; so
// does any line that is not a heading or a cited sentence, since it cannot
// be traced to an entry. A heading the model wrote is not traced to entries
// either: it stays while a sentence under it does.
func ScrubUnderstanding(md string, keep func(id int64) bool) string {
	var out []string
	heading := ""
	for _, line := range strings.Split(md, "\n") {
		if strings.HasPrefix(line, "## ") {
			heading = line
			continue
		}
		_, cites, ok := ParseSentence(line)
		if !ok || slices.ContainsFunc(cites, func(id int64) bool { return !keep(id) }) {
			continue
		}
		if heading != "" {
			if len(out) > 0 {
				out = append(out, "")
			}
			out = append(out, heading)
			heading = ""
		}
		out = append(out, line)
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

// OpenQuestionsHeading is the heading job refresh gives the open questions
// section. The server writes it, not the model.
const OpenQuestionsHeading = "Open questions"

// WithdrawnHeading replaces a model-written heading whose section lost a
// sentence to a withdrawal (ScrubWithdrawn).
const WithdrawnHeading = "(heading removed with a withdrawn entry)"

// ScrubWithdrawn takes withdrawn entry id out of an understanding (PRD
// 10.5): every sentence citing it goes whole, as in ScrubUnderstanding, and
// so does every line that is not a heading or a cited sentence. A heading is
// not traced to entries, but the model wrote it to sum up its section, so a
// section that lost a sentence keeps its other sentences under
// WithdrawnHeading instead of its own heading (the server's Open questions
// heading stays); a section left with no sentence goes. Sections it does
// not touch are kept as ScrubUnderstanding keeps them.
func ScrubWithdrawn(md string, id int64) string {
	type section struct {
		heading string
		lines   []string
		touched bool
	}
	var secs []section
	cur := section{}
	for _, line := range strings.Split(md, "\n") {
		if strings.HasPrefix(line, "## ") {
			secs = append(secs, cur)
			cur = section{heading: line}
			continue
		}
		_, cites, ok := ParseSentence(line)
		switch {
		case !ok:
			cur.touched = cur.touched || mentions(line, id)
		case slices.Contains(cites, id):
			cur.touched = true
		default:
			cur.lines = append(cur.lines, line)
		}
	}
	secs = append(secs, cur)
	var out []string
	for _, s := range secs {
		if len(s.lines) == 0 {
			continue
		}
		h := s.heading
		if s.touched && h != "" && h != "## "+OpenQuestionsHeading {
			h = "## " + WithdrawnHeading
		}
		if h != "" {
			if len(out) > 0 {
				out = append(out, "")
			}
			out = append(out, h)
		}
		out = append(out, s.lines...)
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

// mentions reports whether text cites entry id anywhere as "#id", in a
// citation or not: "#12" but not "#120" or "#1". It is the broad test for
// what withdrawal looks at; what it then removes is decided line by line.
func mentions(text string, id int64) bool {
	tag := "#" + strconv.FormatInt(id, 10)
	for i := 0; ; {
		j := strings.Index(text[i:], tag)
		if j < 0 {
			return false
		}
		end := i + j + len(tag)
		if end == len(text) || text[end] < '0' || text[end] > '9' {
			return true
		}
		i = end
	}
}
