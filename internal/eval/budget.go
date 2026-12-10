package eval

import (
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/seed"
)

// PerCallInput is the input the budget allows for one call of each kind, in
// the caps' estimate (llm.Reservation without the output allowance: half a
// token per byte of system prompt, data and schema, plus
// llm.RequestOverhead; about twice the real count). The offline eval's
// largest calls on 10 Dec 2026 were place 5,134, refresh 5,571, review
// 15,664 and digest 12,898, and TestEvalSeededDataset fails if one goes
// over these. The room above them is for a model's longer understandings,
// which the withdrawal's refresh, review and the digest read back; review's
// is its input bound, jobs.ReviewInputBytes.
var PerCallInput = map[llm.JobKind]int64{
	llm.Place:   6_000,
	llm.Refresh: 9_000,
	llm.Review:  int64(jobs.ReviewInputBytes)/2 + 2_000,
	llm.Digest:  20_000,
}

// RefreshSpare is how many threads beyond the answer key's the budget
// allows job place to start: each costs a refresh.
const RefreshSpare = 2

// BudgetLine is one job kind's share of a run.
type BudgetLine struct {
	Kind   llm.JobKind
	Model  string
	Calls  [2]int // on the scenario's first and second day
	Input  int64  // the caps' estimate, all calls
	Output int64  // every call's max_tokens
	Cost   float64
	Priced bool
}

// Tokens is input and output, as the caps count them.
func (l BudgetLine) Tokens() int64 { return l.Input + l.Output }

// Budget is the most one run can reserve against the caps, before retries:
// for every call the run expects, its input as the caps estimate it and its
// whole output allowance. It is a ceiling, not a forecast: the estimate is
// about twice the real input, and a model rarely uses all of max_tokens.
type Budget struct {
	Dataset string
	Days    [2]time.Time // the scenario's two days, at midnight in the caps' zone
	Lines   []BudgetLine
	PerDay  [2]int64
	Total   int64
	Cost    float64
	Priced  bool // every line has a price
}

// EstimateBudget is the budget of one run on ds with the models of each job
// kind, priced from prices where it has the model.
func EstimateBudget(ds seed.Dataset, zone *time.Location, models map[llm.JobKind]string, prices llm.Prices) (Budget, error) {
	sc, err := ScenarioFor(ds, zone)
	if err != nil {
		return Budget{}, err
	}
	key := ds.AnswerKey()
	day := func(t time.Time) time.Time {
		l := t.In(zone)
		return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, zone)
	}
	b := Budget{Dataset: ds.Name, Days: [2]time.Time{day(sc.Place), day(sc.Withdraw)}, Priced: true}
	for _, k := range []struct {
		kind      llm.JobKind
		maxTokens int
		calls     [2]int
	}{
		// One place per shared entry; one refresh per thread (with spares)
		// and one after the withdrawal; one review; the digest and, on the
		// second day, the brief.
		{llm.Place, jobs.PlaceMaxTokens, [2]int{key.Counts.Shared, 0}},
		{llm.Refresh, jobs.RefreshMaxTokens, [2]int{key.Counts.Threads + RefreshSpare, 1}},
		{llm.Review, jobs.ReviewMaxTokens, [2]int{1, 0}},
		{llm.Digest, jobs.DigestMaxTokens, [2]int{1, 1}},
	} {
		n := k.calls[0] + k.calls[1]
		l := BudgetLine{Kind: k.kind, Model: models[k.kind], Calls: k.calls,
			Input: int64(n) * PerCallInput[k.kind], Output: int64(n) * int64(k.maxTokens)}
		if cost, ok := prices.Cost(l.Model, PerCallInput[k.kind], int64(k.maxTokens)); ok && l.Model != "" {
			l.Cost, l.Priced = cost*float64(n), true
		} else {
			b.Priced = false
		}
		per := PerCallInput[k.kind] + int64(k.maxTokens)
		for d := range 2 {
			b.PerDay[d] += int64(k.calls[d]) * per
		}
		b.Lines = append(b.Lines, l)
		b.Total += l.Tokens()
		b.Cost += l.Cost
	}
	return b, nil
}

// Fits lists the caps the budget could reach on a day: the daily cap across
// all kinds, and a kind's own. A run its caps stop part way has spent, and
// its database cannot be run again (Ready), so admin eval refuses to start
// one. Empty: it fits.
func (b Budget) Fits(caps llm.Caps) []string {
	var out []string
	for d := range 2 {
		if b.PerDay[d] > caps.Daily {
			out = append(out, fmt.Sprintf("%s: up to %d tokens, over the daily cap of %d; for this scratch run set %s=%d",
				b.Days[d].Format("Mon 2 Jan 2006"), b.PerDay[d], caps.Daily, llm.EnvDailyTokens, roundUp(b.PerDay[d])))
		}
		for _, l := range b.Lines {
			limit, ok := caps.Kind[l.Kind]
			if !ok {
				continue
			}
			per := l.Tokens() / int64(max(l.Calls[0]+l.Calls[1], 1))
			if need := int64(l.Calls[d]) * per; need > limit {
				out = append(out, fmt.Sprintf("%s: %s up to %d tokens, over its cap of %d; set %s=%d or unset it",
					b.Days[d].Format("Mon 2 Jan 2006"), l.Kind, need, limit, llm.EnvKindTokens(l.Kind), roundUp(need)))
			}
		}
	}
	return out
}

func roundUp(n int64) int64 {
	const step = 50_000
	return (n + step - 1) / step * step
}

// Write prints the budget.
func (b Budget) Write(w io.Writer) {
	fmt.Fprintf(w, "Budget for one eval run on dataset %s, at most, before retries:\n", b.Dataset)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "  KIND\tMODEL\tCALLS\tINPUT (CAPS' ESTIMATE)\tOUTPUT (MAX_TOKENS)\tTOKENS\tCOST AT MOST")
	for _, l := range b.Lines {
		cost := "-"
		if l.Priced {
			cost = fmt.Sprintf("$%.2f", l.Cost)
		}
		model := l.Model
		if model == "" {
			model = "(none)"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%d\t%d\t%d\t%d\t%s\n", l.Kind, model, l.Calls[0]+l.Calls[1], l.Input, l.Output, l.Tokens(), cost)
	}
	total := "-"
	if b.Priced {
		total = fmt.Sprintf("$%.2f", b.Cost)
	}
	fmt.Fprintf(tw, "  total\t\t\t\t\t%d\t%s\n", b.Total, total)
	tw.Flush()
	fmt.Fprintf(w, "Per day of the caps: %s up to %d tokens; %s up to %d.\n",
		b.Days[0].Format("Mon 2 Jan 2006"), b.PerDay[0], b.Days[1].Format("Mon 2 Jan 2006"), b.PerDay[1])
	fmt.Fprintln(w, "A ceiling, not a forecast: the input is the caps' estimate (about twice the real count) and the output is every")
	fmt.Fprintf(w, "call's whole max_tokens, thinking included. A rejected answer is tried again, at most %d times in all, each a\n", LiveMaxAttempts)
	fmt.Fprintf(w, "billed call. The caps count the run on the dataset's days, %s and %s, in this database only.\n",
		b.Days[0].Format("2 Jan"), b.Days[1].Format("2 Jan"))
	if !b.Priced {
		fmt.Fprintf(w, "Some models have no price in %s, so the cost is not shown for them.\n", llm.EnvPrices)
	}
}
