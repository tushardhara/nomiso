// Package admin implements `nomisod admin`: managing people (with the
// first admin, `bootstrap`), reading LLM usage and cost, and loading,
// benchmarking and evaluating the seeded dataset in a scratch database. It
// runs on the server shell against the database file; shell access is its
// authentication. Admins can also invite and disable people at /admin
// (internal/web, docs/admin.md).
package admin

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/tushardhara/nomiso/internal/config"
	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
)

const usage = `usage: nomisod admin [-db FILE] bootstrap NAME EMAIL
       nomisod admin [-db FILE] person <command>
       nomisod admin [-db FILE] usage [-days N]
       nomisod admin [-db FILE] seed [-dataset m2] [-unplaced] [-force]
       nomisod admin [-db FILE] place --all
       nomisod admin [-db FILE] refresh (--all | -thread ID)
       nomisod admin [-db FILE] benchmark [-dataset m2]
       nomisod admin benchmark -heldout [-fake]
       nomisod admin [-db FILE] review
       nomisod admin [-db FILE] backup -out FILE
       nomisod admin restore -from FILE [-db TARGET] [-force [-no-reconcile]]
       nomisod admin [-db FILE] export -out FILE.json
       nomisod admin import -in FILE.json [-db TARGET]

commands:
  bootstrap NAME EMAIL    add the first admin, who then invites the team at /admin; works only
                          while there is no admin
  person add NAME EMAIL   register a person (NAME: a-z, 0-9, -; EMAIL: their sign-in address)
  person list             list everyone, with role and status
  person admin NAME       make them an admin: they manage people and see settings at /admin
  person unadmin NAME     stop them being an admin (refused for the last admin)
  person disable NAME     stop sign-in and revoke every token and session they hold (refused for
                          the last admin)
  person enable NAME      allow sign-in again (revoked tokens stay revoked)
  usage [-days N]         LLM tokens and estimated cost by job kind and model, and per day
                          against the daily cap, for today and the N-1 days before
                          (the team's time zone; N from 1 to 180, default 7)
  jobs [-days N]          the background queue by job kind (due, postponed, running, done,
                          failed, retried, age of the oldest due job), failed jobs grouped by
                          reason, the shared entries waiting for a thread, and job place's
                          tokens (and cost, with NOMISO_LLM_PRICES) per entry placed. Reads only.
  seed                    load a made-up dataset (PRD 18) into a scratch database: three
                          fictional authors, their entries, threads and links. A second run
                          changes nothing. -unplaced leaves out threads and links (the input
                          for scoring job place). -force loads beside other people, which a
                          real team's database must never get.
  place --all             queue job place for every shared entry still waiting to be placed
                          that has no place job queued or running, including entries whose
                          answers were rejected twice. A running nomisod places them within a
                          minute. nomisod does this at every start too, but skips entries
                          whose answers were rejected, so a restart does not pay for them again.
  refresh --all           queue job refresh for every stale thread that has none queued or
                          running, as the nightly run at 00:30 team time does
  refresh -thread ID      queue job refresh for one thread now, unless it is up to date
                          (not stale) or a refresh is already queued. A running nomisod
                          refreshes it within a minute, on the stronger model and its caps.
  benchmark               the M2 retrieval benchmark (docs/M2-benchmark.md) on a scratch
                          database loaded with seed, at the benchmark's fixed clock; after a
                          -unplaced load, also the placement score of what job place did
                          there. Refuses any database that holds more than the dataset.
                          Changes no data.
  benchmark -heldout      the hybrid retrieval benchmark (docs/retrieval-benchmark.md) in
                          temporary scratch databases (-db is not used): the M2 questions and
                          the fictional teams under FTS5, embeddings and hybrid, with the
                          embedding provider of NOMISO_EMBED_PROVIDER and NOMISO_EMBED_MODEL
                          (sends the fictional texts to it), or -fake for the offline one.
  benchmark -placement    what job place sends on the fictional teams merged into one
                          (docs/intelligence-benchmark.md), in a temporary database: size,
                          the caps' estimate and whether the right thread is offered, under
                          the -threads and -understanding limits given. -live also asks the
                          configured model (billed with a paid provider; at most -max-calls
                          calls, default 120) and scores its answers, never applying them.
  review                  queue job review now, besides its nightly run at 02:00 team time,
                          unless one is already queued or running. A running nomisod runs it
                          within a minute, through the LLM's token caps.
  eval                    the M2 and M3 exit checks, live (docs/M3-eval.md), on a fresh scratch
                          database loaded with seed -unplaced and nothing else: runs job place,
                          refresh, review and prepare_meeting in this process on the
                          dataset's calendar with the configured models and caps, withdraws an
                          entry, and prints the scorecard. Needs ANTHROPIC_API_KEY and a model
                          for place, refresh and review; prints the budget and spends
                          nothing without -yes; refuses when the caps could stop it part way.
                          Exit 0 only if every check passed. Never point a nomisod at that file.
  backup -out FILE        a consistent copy of the database, safe while nomisod runs (VACUUM INTO),
                          mode 0600, never over an existing file; then checks the copy (integrity,
                          search index, schema version) and prints what it holds. A copy that fails
                          a check is removed and the exit code is 1. See docs/backup-restore.md.
  restore -from FILE      checks the backup, then puts it at -db (nomisod stopped). An existing
                          database is refused unless -force, which keeps it (and its -wal/-shm) as
                          TARGET.before-restore-<time>. Until a restore succeeds, TARGET.restore-failed
                          exists and nomisod refuses to start. With -force, the existing database's
                          withdrawals, disabled people and revoked sign-ins are carried over; if it
                          cannot be read the restore refuses, unless -no-reconcile.
  export -out FILE.json   the team export (docs/export-format.md): people, shared entries, withdrawn
                          entries as ids without text, threads, links, insights, settings. No drafts,
                          no sign-in credentials. Never overwrites a file.
  import -in FILE.json    a team export into a new or empty database (-db), in one transaction,
                          keeping ids and times. Everyone signs in again afterwards.

-db defaults to $NOMISO_DB, or nomiso.db in the current directory.
`

// openStore opens the database as nomisod does, so a withdrawal (the
// seeder's) renders a stored digest again with the same template, in the
// configured time zone (PRD 10.5 step 4).
func openStore(ctx context.Context, path string) (*store.Store, error) {
	s, _, err := openConfigured(ctx, path, os.Getenv)
	return s, err
}

// openConfigured is openStore that also returns the configuration, read as
// nomisod reads it (internal/config, with the database's profile marker).
func openConfigured(ctx context.Context, path string, getenv func(string) string) (*store.Store, config.Config, error) {
	s, err := store.Open(ctx, path)
	if err != nil {
		return nil, config.Config{}, err
	}
	stored, err := s.InstallSetting(ctx, store.SettingProfile)
	if err != nil {
		s.Close()
		return nil, config.Config{}, err
	}
	cfg, _, err := config.Load(getenv, stored)
	if err != nil {
		s.Close()
		return nil, config.Config{}, err
	}
	s.SetDigestRender(jobs.CorrectedDigestRender(cfg.Zone))
	s.SetMaxPeople(cfg.MaxPeople)
	return s, cfg, nil
}

// DefaultDB is the database path when neither -db nor $NOMISO_DB is set.
func DefaultDB() string {
	if p := os.Getenv("NOMISO_DB"); p != "" {
		return p
	}
	return "nomiso.db"
}

// Run executes one admin command and returns the process exit code:
// 0 on success, 1 on failure, 2 on bad usage.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runWith(ctx, args, stdout, stderr, time.Now, os.Getenv)
}

// runWith is Run with the clock and the environment (for the caps and
// prices of `usage`) passed in, for tests.
func runWith(ctx context.Context, args []string, stdout, stderr io.Writer, now func() time.Time, getenv func(string) string) int {
	fs := flag.NewFlagSet("nomisod admin", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	dbPath := fs.String("db", DefaultDB(), "database file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rest := fs.Args()
	// restore and import write a new database; seed fills a scratch one.
	if len(rest) >= 1 && rest[0] != "restore" && rest[0] != "import" && rest[0] != "seed" {
		if err := CheckExists(*dbPath, getenv); err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 1
		}
	}
	if len(rest) >= 1 && rest[0] == "usage" {
		return usageCmd(ctx, *dbPath, rest[1:], stdout, stderr, now, getenv)
	}
	if len(rest) >= 1 && rest[0] == "jobs" {
		return jobsCmd(ctx, *dbPath, rest[1:], stdout, stderr, now, getenv)
	}
	if len(rest) >= 1 && rest[0] == "seed" {
		return runSeed(ctx, *dbPath, rest[1:], stdout, stderr)
	}
	if len(rest) >= 1 && rest[0] == "place" {
		return runPlace(ctx, *dbPath, rest[1:], stdout, stderr, now)
	}
	if len(rest) >= 1 && rest[0] == "refresh" {
		return runRefresh(ctx, *dbPath, rest[1:], stdout, stderr, now)
	}
	if len(rest) >= 1 && rest[0] == "benchmark" {
		return runBenchmark(ctx, *dbPath, rest[1:], stdout, stderr, getenv)
	}
	if len(rest) >= 1 && rest[0] == "review" {
		return runReview(ctx, *dbPath, rest[1:], stdout, stderr, now)
	}
	if len(rest) >= 1 {
		switch rest[0] {
		case "backup":
			return runBackup(ctx, *dbPath, rest[1:], stdout, stderr)
		case "restore":
			return runRestore(ctx, *dbPath, rest[1:], stdout, stderr, now)
		case "export":
			return runExport(ctx, *dbPath, rest[1:], stdout, stderr)
		case "import":
			return runImport(ctx, *dbPath, rest[1:], stdout, stderr)
		}
	}
	if len(rest) >= 1 && rest[0] == "eval" {
		return runEval(ctx, *dbPath, rest[1:], stdout, stderr, getenv)
	}
	if len(rest) >= 1 && rest[0] == "bootstrap" {
		return runBootstrap(ctx, *dbPath, rest[1:], stdout, stderr, getenv)
	}
	if len(rest) < 2 || rest[0] != "person" {
		fs.Usage()
		return 2
	}
	cmd, params := rest[1], rest[2:]
	want := map[string]int{"add": 2, "list": 0, "disable": 1, "enable": 1, "admin": 1, "unadmin": 1}
	n, ok := want[cmd]
	if !ok || len(params) != n {
		fs.Usage()
		return 2
	}

	s, err := openStore(ctx, *dbPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()

	switch cmd {
	case "add":
		p, err := s.AddPerson(ctx, params[0], params[1])
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "added %s <%s>\n", p.Name, p.Email)
	case "list":
		ps, err := s.People(ctx)
		if err != nil {
			return fail(stderr, err)
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tEMAIL\tROLE\tSTATUS\tLAST SEEN")
		for _, p := range ps {
			role, seen := "member", p.LastSeen
			if p.Admin {
				role = "admin"
			}
			if seen == "" {
				seen = "never"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", p.Name, p.Email, role, p.Status(s.Now()), seen)
		}
		tw.Flush()
	case "disable":
		revoked, err := s.DisablePerson(ctx, params[0])
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "disabled %s; revoked %d tokens and sessions\n", params[0], revoked)
	case "enable":
		if err := s.EnablePerson(ctx, params[0]); err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "enabled %s; they must sign in again\n", params[0])
	case "admin", "unadmin":
		if err := s.SetAdmin(ctx, 0, params[0], cmd == "admin"); err != nil {
			return fail(stderr, err)
		}
		if cmd == "admin" {
			fmt.Fprintf(stdout, "%s is an admin\n", params[0])
		} else {
			fmt.Fprintf(stdout, "%s is no longer an admin\n", params[0])
		}
	}
	return 0
}

// runBootstrap is `nomisod admin bootstrap NAME EMAIL`: the first admin.
func runBootstrap(ctx context.Context, dbPath string, args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	if len(args) != 2 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	s, cfg, err := openConfigured(ctx, dbPath, getenv)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()
	p, err := s.Bootstrap(ctx, args[0], args[1])
	if errors.Is(err, store.ErrAdminExists) {
		fmt.Fprintln(stderr, "error: this installation already has an admin; bootstrap works once. An admin invites people at /admin; on the server, nomisod admin person admin NAME makes someone an admin")
		return 1
	}
	if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "added %s <%s> as the first admin. Sign in at %s/signin, then invite the team at %s/admin\n",
		p.Name, p.Email, cfg.PublicURL, cfg.PublicURL)
	return 0
}

func fail(stderr io.Writer, err error) int {
	switch {
	case errors.Is(err, store.ErrNotFound):
		fmt.Fprintln(stderr, "error: no such person")
	case errors.Is(err, store.ErrExists):
		fmt.Fprintln(stderr, "error: that name or address is already registered")
	case errors.Is(err, store.ErrTooManyPeople):
		fmt.Fprintf(stderr, "error: %v (NOMISO_MAX_PEOPLE); disable someone first (person disable NAME)\n", err)
	case errors.Is(err, store.ErrLastAdmin):
		fmt.Fprintln(stderr, "error: that is the last admin; make someone else an admin first (person admin NAME)")
	default:
		fmt.Fprintln(stderr, "error:", err)
	}
	return 1
}

// runSeed is `nomisod admin seed`: load a made-up dataset into a scratch
// database.
func runSeed(ctx context.Context, dbPath string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("nomisod admin seed", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	name := fs.String("dataset", "m2", "dataset to load")
	force := fs.Bool("force", false, "load into a database that has other people")
	unplaced := fs.Bool("unplaced", false, "store entries only: no threads, no links")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	ds, err := seed.Get(*name)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	s, err := openStore(ctx, dbPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()
	res, err := seed.Load(ctx, s, ds, seed.Options{Force: *force, Unplaced: *unplaced})
	switch {
	case errors.Is(err, seed.ErrHasPeople):
		fmt.Fprintf(stderr, "error: %s already has people who are not in dataset %s. Load it into a scratch database (-db FILE); -force loads it anyway\n", dbPath, ds.Name)
		return 1
	case err != nil:
		fmt.Fprintln(stderr, "error:", err)
		return 1
	case res.AlreadyLoaded:
		mode := ""
		if res.Unplaced {
			mode = " (unplaced: no threads, no links)"
		}
		fmt.Fprintf(stdout, "dataset %s is already loaded in %s%s; nothing changed\n", ds.Name, dbPath, mode)
		return 0
	}
	fmt.Fprintf(stdout, "loaded dataset %s into %s: %d people, %d captures, %d entries, %d threads, %d links\n",
		ds.Name, dbPath, res.People, res.Captures, len(res.Entries), len(res.Threads), res.Links)
	for _, r := range res.Rejected {
		fmt.Fprintf(stdout, "refused capture %s (entries %s): it matches the secret patterns (%s), as the server would refuse it\n",
			r.Capture, strings.Join(r.Entries, ", "), strings.Join(r.Kinds, ", "))
	}
	return 0
}

// runPlace is `nomisod admin place --all`: queue job place for the shared
// entries still waiting. It sends nothing to a model itself, so every call
// goes through the server's LLM and its caps.
func runPlace(ctx context.Context, dbPath string, args []string, stdout, stderr io.Writer, now func() time.Time) int {
	fs := flag.NewFlagSet("nomisod admin place", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	all := fs.Bool("all", false, "every shared entry still waiting to be placed")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*all || fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	s, err := openStore(ctx, dbPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()
	n, err := jobs.EnqueueUnplaced(ctx, s, now(), true)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	fmt.Fprintf(stdout, "queued %d shared entries for job place; a running nomisod places them within a minute, or nomisod does at its next start\n", n)
	return 0
}

// runRefresh is `nomisod admin refresh`: job refresh on demand (PRD 7.2),
// for every stale thread (--all) or one (-thread ID). Like place --all, it
// only queues: the running nomisod makes the calls, through its caps.
func runRefresh(ctx context.Context, dbPath string, args []string, stdout, stderr io.Writer, now func() time.Time) int {
	fs := flag.NewFlagSet("nomisod admin refresh", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	all := fs.Bool("all", false, "every stale thread")
	thread := fs.Int64("thread", 0, "one thread, by id")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *all == (*thread > 0) || *thread < 0 || fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	s, err := openStore(ctx, dbPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()
	if *all {
		n, err := jobs.EnqueueStale(ctx, s, now())
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 1
		}
		fmt.Fprintf(stdout, "queued job refresh for %d stale threads; a running nomisod refreshes them within a minute each\n", n)
		return 0
	}
	got, err := jobs.EnqueueRefresh(ctx, s, *thread, now())
	if errors.Is(err, store.ErrNotFound) {
		fmt.Fprintf(stderr, "error: no thread %d\n", *thread)
		return 1
	}
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	switch got {
	case jobs.RefreshQueued:
		fmt.Fprintf(stdout, "queued job refresh for thread %d; a running nomisod refreshes it within a minute\n", *thread)
	case jobs.RefreshPending:
		fmt.Fprintf(stdout, "thread %d already has a refresh queued or running; nothing queued\n", *thread)
	default:
		fmt.Fprintf(stdout, "thread %d is up to date: nothing changed since its understanding was written; nothing queued\n", *thread)
	}
	return 0
}
