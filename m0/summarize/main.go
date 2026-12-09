// Command summarize turns M0 test records into the tables of docs/M0-matrix.md.
//
// It reads m0-results/sync-timings.csv and m0-results/paste-route.csv (filled
// in by the founders) and m0-results/raw/calls.jsonl and oauth.jsonl (written
// by the stub), and prints Markdown. Server-side counts are shown next to the
// self-reported ones so they can be cross-checked.
//
// An activity section for the no-typing test (docs/prompts/M0-no-typing.md)
// lists each person's chats by conversation_key, plus the chats in
// m0-results/no-typing.csv that saved nothing.
//
// M0 throwaway: never imported by cmd/ or internal/.
package main

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

func main() {
	dir := flag.String("results", "m0-results", "results directory")
	flag.Parse()
	if err := run(os.Stdout, *dir); err != nil {
		fmt.Fprintln(os.Stderr, "summarize:", err)
		os.Exit(1)
	}
}

var people = []string{"tushar", "akshay", "akhil"}

// syncRow is one line of sync-timings.csv.
type syncRow struct {
	Person, Tool string
	Seconds      float64
	HasSeconds   bool
	Correct      bool
}

// pasteRow is one line of paste-route.csv.
type pasteRow struct {
	Person        string
	Seconds       float64
	HasSeconds    bool
	Useful, Wrong int
}

func run(w io.Writer, dir string) error {
	syncs, err := readSync(filepath.Join(dir, "sync-timings.csv"))
	if err != nil {
		return err
	}
	pastes, err := readPaste(filepath.Join(dir, "paste-route.csv"))
	if err != nil {
		return err
	}
	providers, err := readProviders(filepath.Join(dir, "raw", "oauth.jsonl"))
	if err != nil {
		return err
	}
	server, err := readCalls(filepath.Join(dir, "raw", "calls.jsonl"), providers)
	if err != nil {
		return err
	}

	fmt.Fprintln(w, "## Sync reliability")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Person | Tool | Correct / attempts | Median seconds to share | Server: sync_research ok / rejected |")
	fmt.Fprintln(w, "|---|---|---|---|---|")
	type key struct{ person, tool string }
	best := map[string][]string{}
	incomplete := map[string][]string{}
	hasData := map[string]bool{}
	for _, p := range people {
		for _, tool := range []string{"claude", "chatgpt"} {
			var secs []float64
			correct, total := 0, 0
			for _, r := range syncs {
				if r.Person != p || r.Tool != tool {
					continue
				}
				total++
				if r.Correct {
					correct++
				}
				if r.HasSeconds && r.Correct {
					secs = append(secs, r.Seconds)
				}
			}
			s := server[key{p, tool}]
			med := median(secs)
			hasData[p] = hasData[p] || total > 0
			fmt.Fprintf(w, "| %s | %s | %s | %s | %d / %d |\n", title(p), toolName(tool), frac(correct, total), fmtSecs(med, len(secs)), s.ok, s.rejected)
			if passes(correct, total, syncAttempts, med, len(secs)) {
				best[p] = append(best[p], "route A ("+toolName(tool)+")")
			} else if total > 0 && total < syncAttempts {
				incomplete[p] = append(incomplete[p], fmt.Sprintf("%s %d/%d attempts", toolName(tool), total, syncAttempts))
			}
		}
	}
	if s := server[key{"", "unknown"}]; s.ok+s.rejected > 0 {
		fmt.Fprintf(w, "\nServer calls from unrecognised clients: %d ok, %d rejected.\n", s.ok, s.rejected)
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, "## Paste route")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Person | Chats tried | Useful entries extracted | Wrong or personal items proposed | Median seconds per chat |")
	fmt.Fprintln(w, "|---|---|---|---|---|")
	for _, p := range people {
		var secs []float64
		tried, useful, wrong, worked := 0, 0, 0, 0
		for _, r := range pastes {
			if r.Person != p {
				continue
			}
			tried++
			useful += r.Useful
			wrong += r.Wrong
			if r.Useful > 0 && r.Wrong == 0 {
				worked++
			}
			if r.HasSeconds {
				secs = append(secs, r.Seconds)
			}
		}
		med := median(secs)
		hasData[p] = hasData[p] || tried > 0
		fmt.Fprintf(w, "| %s | %d | %d | %d | %s |\n", title(p), tried, useful, wrong, fmtSecs(med, len(secs)))
		if passes(worked, tried, pasteChats, med, len(secs)) {
			best[p] = append(best[p], "route B (paste)")
		} else if tried > 0 && tried < pasteChats {
			incomplete[p] = append(incomplete[p], fmt.Sprintf("paste %d/%d chats", tried, pasteChats))
		}
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, "## Gate (PRD section 17)")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "A route passes when all attempts were made (10 syncs, or 5 paste chats), at least 80% of them worked, and the median time is under 30 seconds. A paste chat \"worked\" when it gave at least one useful entry and no wrong or personal item.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Person | Passing routes | Passes? |")
	fmt.Fprintln(w, "|---|---|---|")
	for _, p := range people {
		routes := best[p]
		verdict := "No"
		switch {
		case len(routes) > 0:
			verdict = "Yes"
		case len(incomplete[p]) > 0:
			verdict = "Incomplete: " + strings.Join(incomplete[p], ", ")
		case !hasData[p]:
			verdict = "Untested"
		}
		if len(routes) == 0 {
			routes = []string{"none"}
		}
		fmt.Fprintf(w, "| %s | %s | %s |\n", title(p), strings.Join(routes, ", "), verdict)
	}
	return writeActivity(w, dir, providers)
}

// chat is one person's calls under one conversation_key.
type chat struct {
	key, tool, variant string
	searchFirst        bool   // the first call was search_brain
	query              string // that search's query
	drafts, shared     int    // sync_research calls that worked, by share
	failed             int    // calls that did not work
}

// unkeyed counts a person's calls that had no conversation_key.
type unkeyed struct{ search, sync int }

// readActivity groups the tool calls in calls.jsonl by person and
// conversation_key, in order of each chat's first call.
func readActivity(path string, providers map[string]string) (map[string][]*chat, map[string]unkeyed, error) {
	chats := map[string][]*chat{}
	byKey := map[[2]string]*chat{}
	loose := map[string]unkeyed{}
	err := readJSONL(path, func(m map[string]any) {
		tool, _ := m["tool"].(string)
		user, _ := m["user"].(string)
		if tool == "" || user == "" {
			return
		}
		key, _ := m["conversation_key"].(string)
		if key == "" {
			u := loose[user]
			if tool == "search_brain" {
				u.search++
			} else {
				u.sync++
			}
			loose[user] = u
			return
		}
		c := byKey[[2]string{user, key}]
		if c == nil {
			id, _ := m["client_id"].(string)
			variant, _ := m["variant"].(string)
			c = &chat{key: key, tool: providers[id], variant: variant}
			if c.tool == "" {
				c.tool = "unknown"
			}
			if tool == "search_brain" {
				c.searchFirst = true
				c.query, _ = m["query"].(string)
			}
			byKey[[2]string{user, key}] = c
			chats[user] = append(chats[user], c)
		}
		switch {
		case m["outcome"] != "ok":
			c.failed++
		case tool == "sync_research" && m["share"] == "draft":
			c.drafts++
		case tool == "sync_research":
			c.shared++
		}
	})
	return chats, loose, err
}

func writeActivity(w io.Writer, dir string, providers map[string]string) error {
	chats, loose, err := readActivity(filepath.Join(dir, "raw", "calls.jsonl"), providers)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "no-typing.csv")
	rows, err := readCSV(path)
	if err != nil {
		return err
	}
	for i, m := range rows {
		if p := strings.ToLower(m["person"]); !knownPerson(p) {
			return fmt.Errorf("%s row %d: person %q must be one of %v", path, i+2, m["person"], people)
		}
		if t := strings.ToLower(m["tool"]); t != "claude" && t != "chatgpt" {
			return fmt.Errorf("%s row %d: tool %q must be claude or chatgpt", path, i+2, m["tool"])
		}
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, "## Activity (no-typing test)")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "From `raw/calls.jsonl`, one row per person and `conversation_key`. A chat with no call never reaches the server, so the chats that saved nothing come from `no-typing.csv`.")
	for _, p := range people {
		fmt.Fprintln(w)
		fmt.Fprintf(w, "### %s\n\n", title(p))
		var quiet []map[string]string
		for _, r := range rows {
			if strings.ToLower(r["person"]) == p && !yes(r["saved"]) {
				quiet = append(quiet, r)
			}
		}
		if len(chats[p]) == 0 && loose[p] == (unkeyed{}) && len(quiet) == 0 {
			fmt.Fprintln(w, "Nothing recorded.")
			continue
		}
		if len(chats[p]) > 0 {
			fmt.Fprintln(w, "| Chat key | Tool | Variant | Started with a search | Opening query | Draft saves | Shared saves | Failed calls |")
			fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|")
			for _, c := range chats[p] {
				started, query := "no", ""
				if c.searchFirst {
					started, query = "yes", c.query
				}
				fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %d | %d | %d |\n", cell(c.key), toolLabel(c.tool), cell(c.variant), started, cell(query), c.drafts, c.shared, c.failed)
			}
		}
		if u := loose[p]; u != (unkeyed{}) {
			fmt.Fprintf(w, "\nCalls with no conversation_key: %d search, %d save.\n", u.search, u.sync)
		}
		if len(quiet) > 0 {
			fmt.Fprintln(w)
			fmt.Fprintln(w, "Chats that saved nothing (`no-typing.csv`):")
			fmt.Fprintln(w)
			fmt.Fprintln(w, "| Tool | Variant | Chat | Topic | Kind | Search at start | Answer |")
			fmt.Fprintln(w, "|---|---|---|---|---|---|---|")
			for _, r := range quiet {
				fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %s | %s |\n", toolLabel(strings.ToLower(r["tool"])), cell(r["variant"]), cell(r["chat"]), cell(r["topic"]), cell(r["kind"]), cell(r["search_at_start"]), cell(r["answer"]))
			}
		}
	}
	return nil
}

func toolLabel(t string) string {
	if t == "unknown" {
		return "unknown"
	}
	return toolName(t)
}

// cell makes s safe inside a Markdown table cell.
func cell(s string) string {
	return strings.NewReplacer("|", "\\|", "\n", " ", "\r", " ").Replace(s)
}

// Attempts the runbook asks for (PRD section 17).
const (
	syncAttempts = 10
	pasteChats   = 5
)

// passes applies the PRD gate: the full number of attempts was made, at least
// 80% worked, and the median time is under 30 s. Partial data never passes.
func passes(worked, total, required int, med float64, timed int) bool {
	return total >= required && timed > 0 && worked*10 >= total*8 && med < 30
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

func fmtSecs(med float64, n int) string {
	if n == 0 {
		return "untested"
	}
	return strconv.FormatFloat(med, 'f', -1, 64)
}

func frac(a, b int) string {
	if b == 0 {
		return "untested"
	}
	return fmt.Sprintf("%d / %d", a, b)
}

func title(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func toolName(t string) string {
	if t == "chatgpt" {
		return "ChatGPT"
	}
	return "Claude"
}

// readCSV returns rows as maps keyed by lower-case header. A missing file
// gives no rows.
func readCSV(path string) ([]map[string]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	recs, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(recs) == 0 {
		return nil, nil
	}
	head := recs[0]
	var out []map[string]string
	for _, rec := range recs[1:] {
		m := map[string]string{}
		empty := true
		for i, h := range head {
			if i < len(rec) {
				m[strings.ToLower(strings.TrimSpace(h))] = strings.TrimSpace(rec[i])
				if strings.TrimSpace(rec[i]) != "" {
					empty = false
				}
			}
		}
		if !empty {
			out = append(out, m)
		}
	}
	return out, nil
}

func yes(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "y", "yes", "true", "1":
		return true
	}
	return false
}

func readSync(path string) ([]syncRow, error) {
	rows, err := readCSV(path)
	if err != nil {
		return nil, err
	}
	var out []syncRow
	for i, m := range rows {
		r := syncRow{Person: strings.ToLower(m["person"]), Tool: strings.ToLower(m["tool"]), Correct: yes(m["correct"])}
		if !knownPerson(r.Person) {
			return nil, fmt.Errorf("%s row %d: person %q must be one of %v", path, i+2, m["person"], people)
		}
		if r.Tool != "claude" && r.Tool != "chatgpt" {
			return nil, fmt.Errorf("%s row %d: tool %q must be claude or chatgpt", path, i+2, m["tool"])
		}
		if s := m["seconds"]; s != "" {
			v, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return nil, fmt.Errorf("%s row %d: seconds %q: %w", path, i+2, s, err)
			}
			r.Seconds, r.HasSeconds = v, true
		}
		out = append(out, r)
	}
	return out, nil
}

func readPaste(path string) ([]pasteRow, error) {
	rows, err := readCSV(path)
	if err != nil {
		return nil, err
	}
	var out []pasteRow
	for i, m := range rows {
		r := pasteRow{Person: strings.ToLower(m["person"])}
		if !knownPerson(r.Person) {
			return nil, fmt.Errorf("%s row %d: person %q must be one of %v", path, i+2, m["person"], people)
		}
		var err error
		if r.Useful, err = atoi0(m["useful_entries"]); err != nil {
			return nil, fmt.Errorf("%s row %d: useful_entries: %w", path, i+2, err)
		}
		if r.Wrong, err = atoi0(m["wrong_or_personal"]); err != nil {
			return nil, fmt.Errorf("%s row %d: wrong_or_personal: %w", path, i+2, err)
		}
		if s := m["seconds"]; s != "" {
			v, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return nil, fmt.Errorf("%s row %d: seconds %q: %w", path, i+2, s, err)
			}
			r.Seconds, r.HasSeconds = v, true
		}
		out = append(out, r)
	}
	return out, nil
}

func knownPerson(p string) bool {
	for _, q := range people {
		if p == q {
			return true
		}
	}
	return false
}

func atoi0(s string) (int, error) {
	if s == "" {
		return 0, nil
	}
	return strconv.Atoi(s)
}

// readJSONL calls fn for each JSON object line. A missing file is not an error.
func readJSONL(path string, fn func(map[string]any)) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) == nil {
			fn(m)
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}

// readProviders maps OAuth client ids to "claude" or "chatgpt" from the
// redirect URIs each client registered.
func readProviders(path string) (map[string]string, error) {
	out := map[string]string{}
	err := readJSONL(path, func(m map[string]any) {
		if m["event"] != "register" {
			return
		}
		id, _ := m["client_id"].(string)
		uris, _ := m["redirect_uris"].([]any)
		name, _ := m["client_name"].(string)
		out[id] = providerOf(uris, name)
	})
	return out, err
}

func providerOf(uris []any, name string) string {
	for _, u := range uris {
		s, _ := u.(string)
		pu, err := url.Parse(s)
		if err != nil {
			continue
		}
		host := strings.ToLower(pu.Hostname())
		switch {
		case host == "claude.ai" || strings.HasSuffix(host, ".claude.ai") || host == "claude.com":
			return "claude"
		case host == "chatgpt.com" || strings.HasSuffix(host, ".chatgpt.com") || strings.HasSuffix(host, ".openai.com"):
			return "chatgpt"
		}
	}
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "claude"):
		return "claude"
	case strings.Contains(n, "chatgpt") || strings.Contains(n, "openai"):
		return "chatgpt"
	}
	return "unknown"
}

type counts struct{ ok, rejected int }

func readCalls(path string, providers map[string]string) (map[struct{ person, tool string }]counts, error) {
	out := map[struct{ person, tool string }]counts{}
	err := readJSONL(path, func(m map[string]any) {
		if m["tool"] != "sync_research" {
			return
		}
		user, _ := m["user"].(string)
		id, _ := m["client_id"].(string)
		tool := providers[id]
		if tool == "" || tool == "unknown" {
			user, tool = "", "unknown"
		}
		k := struct{ person, tool string }{user, tool}
		c := out[k]
		if m["outcome"] == "ok" {
			c.ok++
		} else {
			c.rejected++
		}
		out[k] = c
	})
	return out, err
}
