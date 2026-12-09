// Package admin implements `nomisod admin`, the only way to manage people.
// It runs on the server shell against the database file; there is no admin
// API over the network (PRD section 9).
package admin

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/tushardhara/nomiso/internal/store"
)

const usage = `usage: nomisod admin [-db FILE] person <command>

commands:
  person add NAME EMAIL   register a founder (NAME: a-z, 0-9, -; EMAIL: their sign-in address)
  person list             list everyone
  person disable NAME     stop sign-in and revoke every token and session they hold
  person enable NAME      allow sign-in again (revoked tokens stay revoked)

-db defaults to $NOMISO_DB, or nomiso.db in the current directory.
`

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
	fs := flag.NewFlagSet("nomisod admin", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	dbPath := fs.String("db", DefaultDB(), "database file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) < 2 || rest[0] != "person" {
		fs.Usage()
		return 2
	}
	cmd, params := rest[1], rest[2:]
	want := map[string]int{"add": 2, "list": 0, "disable": 1, "enable": 1}
	n, ok := want[cmd]
	if !ok || len(params) != n {
		fs.Usage()
		return 2
	}

	s, err := store.Open(ctx, *dbPath)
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
		fmt.Fprintln(tw, "NAME\tEMAIL\tSTATUS\tLAST SEEN")
		for _, p := range ps {
			status, seen := "enabled", p.LastSeen
			if p.Disabled {
				status = "disabled"
			}
			if seen == "" {
				seen = "never"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.Name, p.Email, status, seen)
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
	}
	return 0
}

func fail(stderr io.Writer, err error) int {
	switch {
	case errors.Is(err, store.ErrNotFound):
		fmt.Fprintln(stderr, "error: no such person")
	case errors.Is(err, store.ErrExists):
		fmt.Fprintln(stderr, "error: that name or address is already registered")
	default:
		fmt.Fprintln(stderr, "error:", err)
	}
	return 1
}
