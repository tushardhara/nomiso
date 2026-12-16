package admin

import (
	"context"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/tushardhara/nomiso/internal/llm"
)

// jobsCmd prints `nomisod admin jobs`: the background queue by job kind,
// failed jobs grouped by reason, the entries waiting for job place, and what
// job place cost per entry it decided over the last -days days (readiness
// PRD 2: queue depth and age, retries, failures, tokens per entry). It
// reads only; entry text is never printed, and job errors never hold it.
func jobsCmd(ctx context.Context, dbPath string, args []string, stdout, stderr io.Writer,
	now func() time.Time, getenv func(string) string) int {
	fs := flag.NewFlagSet("nomisod admin jobs", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	days := fs.Int("days", 7, "days of placement cost to report, today included")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || *days < 1 || *days > maxUsageDays {
		fs.Usage()
		return 2
	}
	s, cfg, err := openConfigured(ctx, dbPath, getenv)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()
	prices, err := llm.ParsePrices(getenv(llm.EnvPrices))
	if err != nil {
		return fail(stderr, err)
	}
	at := now()
	queue, err := s.JobQueue(ctx, at)
	if err != nil {
		return fail(stderr, err)
	}
	failures, err := s.JobFailures(ctx)
	if err != nil {
		return fail(stderr, err)
	}
	start, _ := llm.Caps{Zone: cfg.Zone}.Day(at)
	since := start.AddDate(0, 0, -(*days - 1))
	waiting, oldest, placed, err := s.PlacementBacklog(ctx, since)
	if err != nil {
		return fail(stderr, err)
	}
	usage, err := s.LLMUsageSince(ctx, since)
	if err != nil {
		return fail(stderr, err)
	}
	var rows []llm.UsageRow
	for _, u := range usage {
		if u.JobKind == string(llm.Place) {
			rows = append(rows, llm.UsageRow{JobKind: u.JobKind, Model: u.Model, InTokens: u.InTokens, OutTokens: u.OutTokens})
		}
	}
	place := llm.Summarize(rows, prices, cfg.Zone).Total

	fmt.Fprintf(stdout, "Background jobs at %s, %s time\n\n", at.In(cfg.Zone).Format("Mon 2 Jan 2006 15:04"), cfg.Zone)
	if len(queue) == 0 {
		fmt.Fprintln(stdout, "No jobs.")
	} else {
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "KIND\tDUE\tLATER\tRUNNING\tDONE\tFAILED\tRETRIED\tOLDEST DUE")
		for _, q := range queue {
			age := "-"
			if !q.OldestDue.IsZero() {
				age = ago(at.Sub(q.OldestDue))
			}
			fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t%d\t%s\n", q.Kind, q.Due, q.Later, q.Running, q.Done, q.Failed, q.Retried, age)
		}
		tw.Flush()
		fmt.Fprintln(stdout, "\nLATER: postponed (a token cap, or a retry after a failure). RETRIED: claimed more than once.")
	}

	fmt.Fprintln(stdout)
	switch {
	case waiting == 0:
		fmt.Fprintln(stdout, "Placement: no shared entry is waiting for a thread.")
	default:
		fmt.Fprintf(stdout, "Placement: %d shared %s waiting for a thread, the oldest shared %s ago. They are searchable meanwhile.\n",
			waiting, plural(waiting, "entry", "entries"), ago(at.Sub(oldest)))
	}
	fmt.Fprintf(stdout, "Job place over %d %s: %d calls, %d input and %d output tokens, %d %s placed",
		*days, plural(*days, "day", "days"), place.Calls, place.InTokens, place.OutTokens, placed, plural(placed, "entry", "entries"))
	if placed > 0 {
		per := float64(place.InTokens+place.OutTokens) / float64(placed)
		fmt.Fprintf(stdout, "; %.0f tokens per entry placed, %.0f per 1,000", per, per*1000)
		if place.Calls > 0 && place.Unpriced == 0 {
			fmt.Fprintf(stdout, " ($%.2f per 1,000 at %s)", place.Cost/float64(placed)*1000, llm.EnvPrices)
		}
	}
	fmt.Fprintln(stdout, ".")

	fmt.Fprintln(stdout)
	if len(failures) == 0 {
		fmt.Fprintln(stdout, "No failed jobs.")
		return 0
	}
	fmt.Fprintln(stdout, "Failed jobs by reason (numbers shown as N):")
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	for _, f := range failures {
		fmt.Fprintf(tw, "%d\t%s\t%s\n", f.Count, f.Kind, f.Reason)
	}
	tw.Flush()
	return 0
}

// ago prints a duration the way a person reads it: 45s, 12m, 3h, 2d.
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
