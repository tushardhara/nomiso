package admin

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

// Backup and restore (open-source PRD section 2; docs/backup-restore.md).

// sideFiles are the files SQLite keeps beside a database: they belong to it
// and move with it, and a restored database must never meet an old one's.
var sideFiles = []string{"", "-wal", "-shm", "-journal"}

// RestoreMarker is the file a restore of db leaves while it runs and after
// it fails. nomisod does not start while it exists (CheckRestore).
func RestoreMarker(db string) string { return db + ".restore-failed" }

// EnvRequireDB set to 1 says the installation has data, so its database
// file must exist: nomisod and nomisod admin refuse to create an empty one
// in its place (CheckExists). Set it once the first start has created the
// database; it travels with the configuration to a new server.
const EnvRequireDB = "NOMISO_REQUIRE_DB"

// CheckExists refuses a missing database file when getenv(EnvRequireDB) is
// "1". Without it, SQLite creates an empty database at the path, and a
// server whose backup was not restored (Litestream's "no backup found,
// starting fresh" on a wrong bucket or prefix, or a forgotten restore on a
// new server) starts serving no data as if the team had none, and
// replicates that (open-source PRD section 2: never silently start a blank
// production database).
func CheckExists(db string, getenv func(string) string) error {
	switch v := strings.TrimSpace(getenv(EnvRequireDB)); v {
	case "", "0":
		return nil
	case "1":
	default:
		return fmt.Errorf("%s=%q: want 1 or 0", EnvRequireDB, v)
	}
	// A zero-byte file is no database either: SQLite would start an empty
	// one in it.
	if fi, err := os.Lstat(db); err == nil && fi.Size() > 0 {
		return nil
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("database %s: %w", db, err)
	}
	return fmt.Errorf("%s=1 and there is no database at %s (missing or empty), so nothing will create an empty one there. "+
		"If Litestream runs nomisod, it found no backup to restore: check the bucket, endpoint and path in its configuration. "+
		"Otherwise restore the database first (docs/backup-restore.md, docs/BACKUP.md)", EnvRequireDB, db)
}

// CheckRestore refuses to start nomisod on db while a restore of it has
// failed or not finished: SQLite would otherwise start on whatever is there,
// an older database or, with none, a new empty one (open-source PRD section
// 2: "never silently start a blank production DB after a requested restore
// fails").
func CheckRestore(db string) error {
	m := RestoreMarker(db)
	b, err := os.ReadFile(m)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("restore marker %s: %w", m, err)
	}
	return fmt.Errorf("a restore of %s failed or did not finish, so nomisod will not start on it. %s says: %s "+
		"Run `nomisod admin restore` again, or delete that file once the database is the one you want",
		db, m, strings.TrimSpace(string(b)))
}

func subFlags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("nomisod admin "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	return fs
}

// createNew creates path for writing, mode 0600, and refuses one that exists.
func createNew(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("%s already exists; nothing is overwritten, choose a new name", path)
	}
	return f, err
}

// runBackup is `nomisod admin backup -out FILE`.
func runBackup(ctx context.Context, dbPath string, args []string, stdout, stderr io.Writer) int {
	fs := subFlags("backup", stderr)
	out := fs.String("out", "", "file to write; must not exist")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *out == "" || fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	if _, err := os.Stat(dbPath); err != nil {
		fmt.Fprintln(stderr, "error: database:", err)
		return 1
	}
	f, err := createNew(*out)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	if err := f.Close(); err != nil {
		os.Remove(*out)
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	c, err := backup(ctx, dbPath, *out)
	if err != nil {
		for _, suf := range sideFiles {
			os.Remove(*out + suf)
		}
		fmt.Fprintf(stderr, "error: %v\nthe copy failed its checks and was removed; %s is unchanged\n", err, dbPath)
		return 1
	}
	fmt.Fprintf(stdout, "backup of %s written to %s and verified: %s\n", dbPath, *out, c)
	fmt.Fprintln(stdout, "it holds personal data, drafts included: keep it private (docs/backup-restore.md)")
	return 0
}

func backup(ctx context.Context, dbPath, out string) (store.Counts, error) {
	if err := store.BackupFile(ctx, dbPath, out); err != nil {
		return store.Counts{}, err
	}
	return store.VerifyFile(ctx, out)
}

// runRestore is `nomisod admin restore -from FILE [-db TARGET] [-force]`.
// nomisod must be stopped.
func runRestore(ctx context.Context, dbPath string, args []string, stdout, stderr io.Writer, now func() time.Time) int {
	fs := subFlags("restore", stderr)
	from := fs.String("from", "", "backup file written by `nomisod admin backup`")
	target := fs.String("db", dbPath, "database file to restore to")
	force := fs.Bool("force", false, "move an existing database aside instead of refusing")
	noReconcile := fs.Bool("no-reconcile", false, "with -force, do not carry the existing database's withdrawals, "+
		"disabled people and revocations over (only for a database that cannot be read)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *from == "" || *target == "" || fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	existing := existingFiles(*target)
	if len(existing) > 0 && !*force {
		fmt.Fprintf(stderr, "error: %s exists (%s); nothing changed. Stop nomisod, then run again with -force: "+
			"the old files are kept beside it as %s.before-restore-<time>\n", *target, strings.Join(existing, ", "), *target)
		return 1
	}
	// What the database being replaced withdrew, disabled and revoked
	// since the backup is carried over to the restored one, so a restore
	// never brings back withdrawn text or access taken away. Read first:
	// reading may checkpoint its -wal away, so the files are listed again.
	var rev *store.Revocations
	if _, err := os.Lstat(*target); err == nil && !*noReconcile {
		r, err := store.ReadRevocations(ctx, *target)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v; nothing changed. The withdrawals, disabled people and revoked sign-ins of %s "+
				"must be carried over to the restored database, and it cannot be read. If it is damaged, run again "+
				"with -no-reconcile and repeat them by hand (docs/backup-restore.md)\n", err, *target)
			return 1
		}
		// A database with nobody in it (one a stray command created on a
		// new server) has nothing to carry over; read as a source, it
		// would revoke every sign-in in the backup.
		if r.People > 0 {
			rev = &r
		}
		existing = existingFiles(*target)
	}
	marker := RestoreMarker(*target)
	started := now().UTC().Format(time.RFC3339)
	if err := os.WriteFile(marker, []byte(fmt.Sprintf("restore of %s from %s started %s and did not finish.\n", *target, *from, started)), 0o600); err != nil {
		fmt.Fprintf(stderr, "error: write %s: %v; nothing changed\n", marker, err)
		return 1
	}
	c, carried, aside, err := restore(ctx, *from, *target, existing, rev, now)
	if err != nil {
		state := *target + " was not changed."
		if len(aside) > 0 {
			state = "the database that was at " + *target + " is now " + strings.Join(aside, ", ") + "."
		}
		reason := fmt.Sprintf("restore of %s from %s failed at %s: %v; %s\n", *target, *from, now().UTC().Format(time.RFC3339), err, state)
		if werr := os.WriteFile(marker, []byte(reason), 0o600); werr != nil {
			fmt.Fprintf(stderr, "error: write %s: %v\n", marker, werr)
		}
		fmt.Fprintf(stderr, "error: %snomisod will not start on %s while %s exists.\n", reason, *target, marker)
		return 1
	}
	if err := os.Remove(marker); err != nil {
		fmt.Fprintf(stderr, "error: restored, but %s could not be removed, so nomisod will not start: %v\n", marker, err)
		return 1
	}
	fmt.Fprintf(stdout, "restored %s from %s and verified: %s\n", *target, *from, c)
	for _, a := range aside {
		fmt.Fprintf(stdout, "the old %s is kept as %s; delete it when you no longer need it\n", filepath.Base(*target), a)
	}
	switch {
	case rev != nil:
		fmt.Fprintf(stdout, "carried over from the database it replaced: %d entries withdrawn, %d people disabled, %d sign-ins revoked\n",
			carried.Withdrawn, carried.Disabled, carried.Revoked)
		if len(carried.Mismatched) > 0 {
			fmt.Fprintf(stdout, "warning: entries %v were withdrawn in the replaced database but are other entries in the backup "+
				"(another installation's backup?), so they were left alone; check them\n", carried.Mismatched)
		}
		if len(carried.Kept) > 0 {
			fmt.Fprintf(stdout, "warning: %s, disabled in the replaced database, is the backup's last admin and stays enabled: "+
				"add another admin, then run `nomisod admin person disable NAME`\n", strings.Join(carried.Kept, ", "))
		}
	case *noReconcile:
		fmt.Fprintln(stdout, "-no-reconcile: withdrawals, disabled people and revoked sign-ins since this backup are not in it: "+
			"repeat them by hand (docs/backup-restore.md)")
	default:
		fmt.Fprintln(stdout, "there was no database, or only an empty one, to carry withdrawals over from: withdrawals, disabled people "+
			"and revoked sign-ins made after this backup was taken are not in it; repeat them by hand (docs/backup-restore.md)")
	}
	return 0
}

// existingFiles lists the database file and its side files at target.
func existingFiles(target string) []string {
	var out []string
	for _, suf := range sideFiles {
		if _, err := os.Lstat(target + suf); err == nil {
			out = append(out, target+suf)
		}
	}
	return out
}

// restore copies from into a new file beside target, checks the copy,
// carries rev over to it (none when rev is nil), moves the existing files
// aside, renames the copy into place and opens it as nomisod would. It
// returns the files moved aside, also on failure.
func restore(ctx context.Context, from, target string, existing []string, rev *store.Revocations,
	now func() time.Time) (store.Counts, store.Carried, []string, error) {
	var carried store.Carried
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, filepath.Base(target)+".restoring-*")
	if err != nil {
		return store.Counts{}, carried, nil, err
	}
	name := tmp.Name()
	defer func() {
		for _, suf := range sideFiles {
			os.Remove(name + suf) // gone after the rename; left only by a failure
		}
	}()
	err = copyInto(tmp, from)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return store.Counts{}, carried, nil, fmt.Errorf("copy the backup: %w", err)
	}
	if _, err := store.VerifyFile(ctx, name); err != nil {
		return store.Counts{}, carried, nil, fmt.Errorf("the backup failed its checks: %w", err)
	}
	// Carry over on the copy, before anything at target moves: a failure
	// here leaves the replaced database where it was, so a second restore
	// reads it whole again.
	if rev != nil {
		s, err := store.Open(ctx, name)
		if err != nil {
			return store.Counts{}, carried, nil, fmt.Errorf("open the restored copy: %w", err)
		}
		if carried, err = s.CarryOver(ctx, *rev); err != nil {
			s.Close()
			return store.Counts{}, carried, nil, fmt.Errorf("carry over the replaced database's withdrawals and revocations: %w", err)
		}
		if err := s.Close(); err != nil {
			return store.Counts{}, carried, nil, err
		}
		// Closing checkpoints the copy's write-ahead log into it; only the
		// main file is renamed, so a log left behind would lose the carry-over.
		if _, err := os.Lstat(name + "-wal"); err == nil {
			return store.Counts{}, carried, nil, fmt.Errorf("the restored copy kept a write-ahead log after closing; nothing was changed")
		}
	}
	var aside []string
	stamp := now().UTC().Format("20060102T150405Z")
	for _, p := range existing {
		dst := target + ".before-restore-" + stamp + strings.TrimPrefix(p, target)
		if _, err := os.Lstat(dst); err == nil {
			return store.Counts{}, carried, aside, fmt.Errorf("%s already exists; try again in a second", dst)
		}
		if err := os.Rename(p, dst); err != nil {
			return store.Counts{}, carried, aside, err
		}
		aside = append(aside, dst)
	}
	if err := os.Rename(name, target); err != nil {
		return store.Counts{}, carried, aside, err
	}
	if err := syncDir(dir); err != nil {
		return store.Counts{}, carried, aside, err
	}
	s, err := store.Open(ctx, target)
	if err != nil {
		return store.Counts{}, carried, aside, fmt.Errorf("open the restored database: %w", err)
	}
	if err := s.Close(); err != nil {
		return store.Counts{}, carried, aside, err
	}
	c, err := store.VerifyFile(ctx, target)
	return c, carried, aside, err
}

func copyInto(dst *os.File, from string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	if _, err := io.Copy(dst, src); err != nil {
		return err
	}
	return dst.Sync()
}

// syncDir makes a rename in dir durable.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
