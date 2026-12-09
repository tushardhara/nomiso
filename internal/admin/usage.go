package admin

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/store"
)

// maxUsageDays is how far back the report reaches: llm_usage rows are kept
// 180 days (PRD 10.6).
const maxUsageDays = 180

// usageCmd prints `nomisod admin usage`: the llm_usage part of PRD 18's
// "Weekly cost" for today and the days before it, in the team's zone, with
// the caps and prices the server reads from the same environment.
func usageCmd(ctx context.Context, dbPath string, args []string, stdout, stderr io.Writer,
	now func() time.Time, getenv func(string) string) int {
	fs := flag.NewFlagSet("nomisod admin usage", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	days := fs.Int("days", 7, "days to report, today included")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || *days < 1 || *days > maxUsageDays {
		fs.Usage()
		return 2
	}

	zone, err := time.LoadLocation(jobs.TeamZone)
	if err != nil {
		return fail(stderr, err)
	}
	caps, err := llm.CapsFromEnv(getenv, zone)
	if err != nil {
		return fail(stderr, err)
	}
	prices, err := llm.ParsePrices(getenv(llm.EnvPrices))
	if err != nil {
		return fail(stderr, err)
	}
	s, err := store.Open(ctx, dbPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()

	end := now()
	today, _ := caps.Day(end)
	since := today.AddDate(0, 0, -(*days - 1))
	rows, err := s.LLMUsageSince(ctx, since)
	if err != nil {
		return fail(stderr, err)
	}
	urows := make([]llm.UsageRow, 0, len(rows))
	for _, r := range rows {
		created, err := time.Parse(store.TimeLayout, r.Created)
		if err != nil {
			return fail(stderr, fmt.Errorf("llm_usage %d: created %q: %w", r.ID, r.Created, err))
		}
		urows = append(urows, llm.UsageRow{JobKind: r.JobKind, Model: r.Model, InTokens: r.InTokens, OutTokens: r.OutTokens, Created: created})
	}
	writeUsage(stdout, llm.Summarize(urows, prices, zone), caps, prices, *days, since, end.In(zone))
	return 0
}

func writeUsage(w io.Writer, rep llm.UsageReport, caps llm.Caps, prices llm.Prices, days int, since, until time.Time) {
	const day = "Mon 2 Jan 2006"
	fmt.Fprintf(w, "LLM usage for %d %s, %s 00:00 to %s, %s time\n", days, plural(days, "day", "days"),
		since.Format(day), until.Format(day+" 15:04"), caps.Zone)
	if rep.Total.Calls == 0 {
		fmt.Fprintln(w, "\nNo LLM calls in this period.")
	} else {
		if len(prices) > 0 {
			fmt.Fprintf(w, "Cost is estimated from %s in US dollars, every input token at the plain input price.\n", llm.EnvPrices)
		}
		fmt.Fprintln(w)
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "KIND\tMODEL\tCALLS\tINPUT\tOUTPUT\tCOST")
		for _, l := range rep.Lines {
			fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\t%s\n", l.JobKind, l.Model, l.Calls, l.InTokens, l.OutTokens, cost(l))
		}
		tw.Flush()

		fmt.Fprintln(w)
		tw = tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "MODEL\tCALLS\tINPUT\tOUTPUT\tCOST")
		for _, l := range rep.Models {
			fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%s\n", l.Model, l.Calls, l.InTokens, l.OutTokens, cost(l))
		}
		t := rep.Total
		fmt.Fprintf(tw, "total\t%d\t%d\t%d\t%s\n", t.Calls, t.InTokens, t.OutTokens, cost(t))
		tw.Flush()

		fmt.Fprintln(w)
		tw = tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "DAY\tTOKENS\tOF DAILY CAP")
		for _, d := range rep.Days {
			fmt.Fprintf(tw, "%s\t%d\t%d%%\n", d.Day.Format(day), d.Tokens(), d.Tokens()*100/caps.Daily)
		}
		tw.Flush()
		if len(rep.Unpriced) > 0 {
			fmt.Fprintf(w, "\nNo price for %s, so their calls are not in the cost (set %s).\n",
				strings.Join(rep.Unpriced, ", "), llm.EnvPrices)
		}
	}
	fmt.Fprintf(w, "\nCaps: %s.\n", caps.Describe())
}

// cost prints a line's estimated cost: "-" with no priced call, and a
// marker when some calls had no price.
func cost(l llm.UsageLine) string {
	switch {
	case l.Unpriced == l.Calls:
		return "-"
	case l.Unpriced > 0:
		return fmt.Sprintf("$%.4f + unpriced", l.Cost)
	}
	return fmt.Sprintf("$%.4f", l.Cost)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
