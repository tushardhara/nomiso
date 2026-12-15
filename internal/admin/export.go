package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/tushardhara/nomiso/internal/store"
)

// Team export and import (open-source PRD section 3; docs/export-format.md).

// runExport is `nomisod admin export -out FILE.json`: the team export.
func runExport(ctx context.Context, dbPath string, args []string, stdout, stderr io.Writer) int {
	flags := subFlags("export", stderr)
	out := flags.String("out", "", "JSON file to write; must not exist")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *out == "" || flags.NArg() != 0 {
		flags.Usage()
		return 2
	}
	if _, err := os.Stat(dbPath); err != nil {
		fmt.Fprintln(stderr, "error: database:", err)
		return 1
	}
	s, err := openStore(ctx, dbPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()
	x, err := s.ExportTeam(ctx)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	b, err := json.MarshalIndent(x, "", "  ")
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	if err := writeNew(*out, append(b, '\n')); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	shared, withdrawn := 0, 0
	for _, e := range x.Entries {
		if e.Status == store.StatusShared {
			shared++
		} else {
			withdrawn++
		}
	}
	fmt.Fprintf(stdout, "team export (format %s version %d) written to %s: %d people, %d shared entries, %d withdrawn (ids only), "+
		"%d threads, %d links, %d insights; no drafts, no sign-in credentials\n",
		x.Format, x.Version, *out, len(x.People), shared, withdrawn, len(x.Threads), len(x.Links), len(x.Insights))
	fmt.Fprintln(stdout, "it holds personal data: keep it private (docs/export-format.md)")
	return 0
}

// writeNew writes b to a new file, mode 0600, and syncs it; a file that
// exists is refused, and a failed write leaves no file.
func writeNew(path string, b []byte) error {
	f, err := createNew(path)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

// runImport is `nomisod admin import -in FILE.json [-db TARGET]`: a team
// export into an empty database.
func runImport(ctx context.Context, dbPath string, args []string, stdout, stderr io.Writer) int {
	flags := subFlags("import", stderr)
	in := flags.String("in", "", "team export written by `nomisod admin export`")
	target := flags.String("db", dbPath, "database file to import into; new or empty")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *in == "" || *target == "" || flags.NArg() != 0 {
		flags.Usage()
		return 2
	}
	b, err := os.ReadFile(*in)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	var x store.Export
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields() // a field this binary does not know would be lost
	if err := dec.Decode(&x); err != nil {
		fmt.Fprintf(stderr, "error: %s is not a team export this binary reads: %v\n", *in, err)
		return 1
	}
	_, statErr := os.Stat(*target)
	created := errors.Is(statErr, fs.ErrNotExist)
	c, err := importInto(ctx, *target, x)
	if err != nil {
		if created {
			// No empty database is left behind for nomisod to start on.
			for _, suf := range sideFiles {
				os.Remove(*target + suf)
			}
		}
		if errors.Is(err, store.ErrNotEmpty) {
			fmt.Fprintf(stderr, "error: %s already has people or entries; import only goes into a new or empty database. Nothing changed\n", *target)
			return 1
		}
		fmt.Fprintf(stderr, "error: %v\nnothing was imported\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "imported %s into %s and checked the counts: %s\n", *in, *target, c)
	fmt.Fprintln(stdout, "no sign-in moved with the data: everyone signs in again, and separate OAuth credentials "+
		"(assistant connectors, CLI logins) must be reissued after migration")
	return 0
}

func importInto(ctx context.Context, target string, x store.Export) (store.Counts, error) {
	s, err := openStore(ctx, target)
	if err != nil {
		return store.Counts{}, err
	}
	c, err := s.ImportTeam(ctx, x)
	return c, errors.Join(err, s.Close())
}
