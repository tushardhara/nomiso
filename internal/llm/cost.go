package llm

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// EnvPrices is the price table the cost report uses (PRD 15 and 18).
	// There are no prices in code: model names are config, and prices
	// change. Unset, the report shows tokens and no cost. The format is in
	// ParsePrices; the example in deploy/nomisod/config.env.example and
	// PRD 15 has the prices of the day it was checked.
	EnvPrices = "NOMISO_LLM_PRICES"
)

// Price is what one model costs, in US dollars per million tokens.
type Price struct {
	In, Out float64
	// Over, when above 0, is a prompt length in tokens. A call whose input
	// is over it pays OverIn and OverOut for all its tokens: "a request whose
	// prompt is over 100,000 tokens pays higher prices", and "A request's
	// prompt length counts all of its input tokens, including cache reads
	// and cache writes" (https://platform.claude.com/docs/en/about-claude/pricing,
	// "Long context pricing", checked 10 Dec 2026). llm_usage.in_tokens
	// counts the same tokens, so the tier of each row is exact.
	Over            int64
	OverIn, OverOut float64
}

// Prices maps a model name, as llm_usage stores it, to its price.
type Prices map[string]Price

// ParsePrices reads a price table: entries separated by ";", each
// MODEL=IN/OUT in US dollars per million input and output tokens, optionally
// followed by ",>N=IN/OUT" for the prices of a call whose prompt is over N
// tokens. Spaces around the parts are ignored. For example:
//
//	small-model=0.10/0.50,>100000=0.50/2.50; mid-model=2/10
//
// An empty string is an empty table.
func ParsePrices(s string) (Prices, error) {
	p := Prices{}
	for _, entry := range strings.Split(s, ";") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		model, rest, ok := strings.Cut(entry, "=")
		model = strings.TrimSpace(model)
		if !ok || model == "" || strings.ContainsAny(model, " \t,>/") {
			return nil, fmt.Errorf("llm: %s: %q: want MODEL=IN/OUT", EnvPrices, entry)
		}
		if _, dup := p[model]; dup {
			return nil, fmt.Errorf("llm: %s: %s priced twice", EnvPrices, model)
		}
		base, over, hasOver := strings.Cut(rest, ",")
		var pr Price
		var err error
		if pr.In, pr.Out, err = parsePair(base); err != nil {
			return nil, fmt.Errorf("llm: %s: %s: %w", EnvPrices, model, err)
		}
		if hasOver {
			n, pair, ok := strings.Cut(strings.TrimSpace(over), "=")
			num, isOver := strings.CutPrefix(strings.TrimSpace(n), ">")
			if !ok || !isOver {
				return nil, fmt.Errorf("llm: %s: %s: %q: want >TOKENS=IN/OUT", EnvPrices, model, over)
			}
			if pr.Over, err = strconv.ParseInt(strings.TrimSpace(num), 10, 64); err != nil || pr.Over <= 0 {
				return nil, fmt.Errorf("llm: %s: %s: %q is not a token count above 0", EnvPrices, model, num)
			}
			if pr.OverIn, pr.OverOut, err = parsePair(pair); err != nil {
				return nil, fmt.Errorf("llm: %s: %s over %d: %w", EnvPrices, model, pr.Over, err)
			}
		}
		p[model] = pr
	}
	return p, nil
}

func parsePair(s string) (in, out float64, err error) {
	a, b, ok := strings.Cut(s, "/")
	if !ok {
		return 0, 0, fmt.Errorf("%q: want IN/OUT", strings.TrimSpace(s))
	}
	if in, err = parseUSD(a); err == nil {
		out, err = parseUSD(b)
	}
	return in, out, err
}

func parseUSD(s string) (float64, error) {
	s = strings.TrimSpace(s)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 || math.IsInf(v, 0) || math.IsNaN(v) {
		return 0, fmt.Errorf("%q is not a price in dollars per million tokens", s)
	}
	return v, nil
}

// Cost estimates one call's cost in US dollars. It reports false for a
// model with no price. Every input token is priced as plain input: llm_usage
// does not split out cache reads (cheaper) and cache writes (1.25x or 2x),
// so with caching the figure is an estimate.
func (p Prices) Cost(model string, in, out int64) (float64, bool) {
	pr, ok := p[model]
	if !ok {
		return 0, false
	}
	pin, pout := pr.In, pr.Out
	if pr.Over > 0 && in > pr.Over {
		pin, pout = pr.OverIn, pr.OverOut
	}
	return (float64(in)*pin + float64(out)*pout) / 1e6, true
}

// Models lists the priced models, sorted.
func (p Prices) Models() []string {
	out := make([]string, 0, len(p))
	for m := range p {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

// Describe says which models have a price, for the start-up log.
func (p Prices) Describe() string {
	if len(p) == 0 {
		return "no prices (" + EnvPrices + " unset), so `nomisod admin usage` shows tokens without cost"
	}
	return "prices for " + strings.Join(p.Models(), ", ") + " (from " + EnvPrices + ")"
}

// UsageRow is one llm_usage row: one billed call.
type UsageRow struct {
	JobKind, Model      string
	InTokens, OutTokens int64
	Created             time.Time
}

// UsageLine adds up calls.
type UsageLine struct {
	JobKind, Model      string // empty where the line adds over it
	Calls               int
	InTokens, OutTokens int64
	// Cost is the estimated cost in US dollars of the calls whose model has
	// a price; Unpriced counts the others, whose cost is not in it.
	Cost     float64
	Unpriced int
}

func (l *UsageLine) add(r UsageRow, cost float64, priced bool) {
	l.Calls++
	l.InTokens += r.InTokens
	l.OutTokens += r.OutTokens
	if priced {
		l.Cost += cost
	} else {
		l.Unpriced++
	}
}

// Tokens is input and output together, as the caps count them.
func (l UsageLine) Tokens() int64 { return l.InTokens + l.OutTokens }

// UsageDay is one day's total.
type UsageDay struct {
	Day time.Time // midnight starting the day, in the report's zone
	UsageLine
}

// UsageReport is the usage and estimated cost of a period (PRD 18, "Weekly
// cost": llm_usage plus hosting; this is the llm_usage part).
type UsageReport struct {
	Lines    []UsageLine // by job kind, then model
	Models   []UsageLine // by model
	Days     []UsageDay  // the days with any usage, oldest first; embeddings left out
	Total    UsageLine
	Unpriced []string // models with usage and no price, sorted
}

// Summarize adds up rows by job kind and model, by model, by day in zone and
// in total, pricing each call on its own (a tier depends on one call's
// prompt length).
func Summarize(rows []UsageRow, prices Prices, zone *time.Location) UsageReport {
	if zone == nil {
		zone = time.UTC
	}
	type key struct{ kind, model string }
	lines := map[key]*UsageLine{}
	models := map[string]*UsageLine{}
	days := map[time.Time]*UsageDay{}
	unpriced := map[string]bool{}
	var rep UsageReport
	for _, r := range rows {
		cost, ok := prices.Cost(r.Model, r.InTokens, r.OutTokens)
		if !ok {
			unpriced[r.Model] = true
		}
		k := key{r.JobKind, r.Model}
		if lines[k] == nil {
			lines[k] = &UsageLine{JobKind: r.JobKind, Model: r.Model}
		}
		lines[k].add(r, cost, ok)
		if models[r.Model] == nil {
			models[r.Model] = &UsageLine{Model: r.Model}
		}
		models[r.Model].add(r, cost, ok)
		rep.Total.add(r, cost, ok)
		if r.JobKind == EmbedUsageKind {
			continue // Days are measured against the daily cap, which embeddings are outside
		}
		start, _ := Caps{Zone: zone}.Day(r.Created)
		if days[start] == nil {
			days[start] = &UsageDay{Day: start}
		}
		days[start].add(r, cost, ok)
	}

	kindOrder := map[string]int{}
	for i, k := range JobKinds {
		kindOrder[string(k)] = i + 1 // unknown kinds (0) sort last, by name
	}
	rank := func(kind string) int {
		if n := kindOrder[kind]; n > 0 {
			return n
		}
		return len(JobKinds) + 1
	}
	for _, l := range lines {
		rep.Lines = append(rep.Lines, *l)
	}
	sort.Slice(rep.Lines, func(i, j int) bool {
		a, b := rep.Lines[i], rep.Lines[j]
		if ra, rb := rank(a.JobKind), rank(b.JobKind); ra != rb {
			return ra < rb
		}
		if a.JobKind != b.JobKind {
			return a.JobKind < b.JobKind
		}
		return a.Model < b.Model
	})
	for _, l := range models {
		rep.Models = append(rep.Models, *l)
	}
	sort.Slice(rep.Models, func(i, j int) bool { return rep.Models[i].Model < rep.Models[j].Model })
	for _, d := range days {
		rep.Days = append(rep.Days, *d)
	}
	sort.Slice(rep.Days, func(i, j int) bool { return rep.Days[i].Day.Before(rep.Days[j].Day) })
	for m := range unpriced {
		rep.Unpriced = append(rep.Unpriced, m)
	}
	sort.Strings(rep.Unpriced)
	return rep
}
