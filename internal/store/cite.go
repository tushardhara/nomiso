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
