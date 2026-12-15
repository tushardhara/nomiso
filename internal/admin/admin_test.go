package admin

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/store"
)

func run(t *testing.T, db string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(context.Background(), append([]string{"-db", db}, args...), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestPersonLifecycle(t *testing.T) {
	db := filepath.Join(t.TempDir(), "nomiso.db")

	if code, out, errOut := run(t, db, "person", "add", "ada", "Ada@Example.com"); code != 0 || !strings.Contains(out, "added ada <ada@example.com>") {
		t.Fatalf("add: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, _, errOut := run(t, db, "person", "add", "ada", "x@example.com"); code != 1 || !strings.Contains(errOut, "already registered") {
		t.Fatalf("duplicate add: code=%d err=%q", code, errOut)
	}
	code, out, _ := run(t, db, "person", "list")
	if code != 0 || !strings.Contains(out, "ada") || !strings.Contains(out, "member  active") || !strings.Contains(out, "never") {
		t.Fatalf("list: code=%d out=%q", code, out)
	}
	if code, out, _ := run(t, db, "person", "disable", "ada"); code != 0 || !strings.Contains(out, "revoked 0") {
		t.Fatalf("disable: code=%d out=%q", code, out)
	}
	if _, out, _ := run(t, db, "person", "list"); !strings.Contains(out, "disabled") {
		t.Fatalf("list after disable: %q", out)
	}
	if code, _, errOut := run(t, db, "person", "disable", "nobody"); code != 1 || !strings.Contains(errOut, "no such person") {
		t.Fatalf("disable unknown: code=%d err=%q", code, errOut)
	}
	if code, out, _ := run(t, db, "person", "enable", "ada"); code != 0 || !strings.Contains(out, "enabled ada") {
		t.Fatalf("enable: code=%d out=%q", code, out)
	}
}

func TestBootstrapAndAdmins(t *testing.T) {
	db := filepath.Join(t.TempDir(), "nomiso.db")
	if code, out, errOut := run(t, db, "bootstrap", "ada", "ada@example.com"); code != 0 ||
		!strings.Contains(out, "added ada <ada@example.com> as the first admin") || !strings.Contains(out, "/signin") {
		t.Fatalf("bootstrap: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, _, errOut := run(t, db, "bootstrap", "eve", "eve@example.com"); code != 1 || !strings.Contains(errOut, "already has an admin") {
		t.Fatalf("second bootstrap: code=%d err=%q", code, errOut)
	}
	if code, _, errOut := run(t, db, "person", "unadmin", "ada"); code != 1 || !strings.Contains(errOut, "last admin") {
		t.Fatalf("unadmin the last admin: code=%d err=%q", code, errOut)
	}
	if code, _, errOut := run(t, db, "person", "disable", "ada"); code != 1 || !strings.Contains(errOut, "last admin") {
		t.Fatalf("disable the last admin: code=%d err=%q", code, errOut)
	}
	run(t, db, "person", "add", "bo", "bo@example.com")
	if code, out, _ := run(t, db, "person", "admin", "bo"); code != 0 || out != "bo is an admin\n" {
		t.Fatalf("admin bo: code=%d out=%q", code, out)
	}
	if code, out, _ := run(t, db, "person", "unadmin", "ada"); code != 0 || out != "ada is no longer an admin\n" {
		t.Fatalf("unadmin ada: code=%d out=%q", code, out)
	}
	if code, _, errOut := run(t, db, "person", "admin", "nobody"); code != 1 || !strings.Contains(errOut, "no such person") {
		t.Fatalf("admin unknown: code=%d err=%q", code, errOut)
	}
	_, out, _ := run(t, db, "person", "list")
	if !strings.Contains(out, "ada   ada@example.com  member  active") || !strings.Contains(out, "bo    bo@example.com   admin   active") {
		t.Fatalf("list: %q", out)
	}
}

func TestUsageErrors(t *testing.T) {
	db := filepath.Join(t.TempDir(), "nomiso.db")
	for _, args := range [][]string{
		{},
		{"person"},
		{"person", "add", "ada"},
		{"person", "remove", "ada"},
		{"people", "list"},
		{"person", "list", "extra"},
		{"person", "admin"},
		{"bootstrap", "ada"},
		{"seed", "extra"},
		{"seed", "-bogus"},
		{"place"},
		{"place", "--all", "extra"},
		{"place", "-bogus"},
		{"refresh"},
		{"refresh", "--all", "-thread", "1"},
		{"refresh", "-thread", "-3"},
		{"refresh", "--all", "extra"},
		{"benchmark", "extra"},
		{"benchmark", "-bogus"},
		{"backup"},
		{"backup", "-out", "x.db", "extra"},
		{"restore"},
		{"restore", "-from", "x.db", "extra"},
		{"export"},
		{"export", "-bogus"},
		{"import"},
		{"import", "-in", "x.json", "extra"},
	} {
		if code, _, errOut := run(t, db, args...); code != 2 || !strings.Contains(errOut, "usage:") {
			t.Errorf("%v: code=%d err=%q", args, code, errOut)
		}
	}
}

func TestSeed(t *testing.T) {
	db := filepath.Join(t.TempDir(), "scratch.db")
	code, out, errOut := run(t, db, "seed", "-dataset", "m2")
	if code != 0 || !strings.Contains(out, "loaded dataset m2") || !strings.Contains(out, "3 people") ||
		!strings.Contains(out, "8 threads") || !strings.Contains(out, "refused capture c33 (entries e35)") {
		t.Fatalf("seed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, _, errOut := run(t, db, "seed", "-dataset", "m9"); code != 2 || !strings.Contains(errOut, `no dataset "m9"`) {
		t.Fatalf("unknown dataset: code=%d err=%q", code, errOut)
	}
	if strings.Contains(out, "Q7tW2xZ9") || strings.Contains(errOut, "Q7tW2xZ9") {
		t.Fatal("the fake key was printed")
	}
	if code, out, _ := run(t, db, "seed"); code != 0 || !strings.Contains(out, "already loaded") {
		t.Fatalf("second seed: code=%d out=%q", code, out)
	}
	if _, out, _ := run(t, db, "person", "list"); !strings.Contains(out, "fictional-ada@example.com") {
		t.Fatalf("people after seeding: %q", out)
	}

	// A database with a real person is refused unless forced.
	db = filepath.Join(t.TempDir(), "team.db")
	if code, _, _ := run(t, db, "person", "add", "ada", "ada@example.com"); code != 0 {
		t.Fatal("add person")
	}
	if code, _, errOut := run(t, db, "seed"); code != 1 || !strings.Contains(errOut, "scratch database") {
		t.Fatalf("seed beside a person: code=%d err=%q", code, errOut)
	}
	if code, out, errOut := run(t, db, "seed", "-force", "-unplaced"); code != 0 || !strings.Contains(out, "0 threads, 0 links") {
		t.Fatalf("forced unplaced seed: code=%d out=%q err=%q", code, out, errOut)
	}
	// Seeding again says which way it was loaded.
	if code, out, _ := run(t, db, "seed", "-force"); code != 0 || !strings.Contains(out, "already loaded") || !strings.Contains(out, "unplaced") {
		t.Fatalf("seed after an unplaced seed: code=%d out=%q", code, out)
	}
}

// place --all queues every shared entry still waiting that has no place
// job queued or running: loading the dataset queued one per shared entry
// (the store does on sharing), so it queues none until those have failed,
// say for want of a model, and then all 58 (the draft and the withdrawn
// entry never).
func TestPlaceAll(t *testing.T) {
	db := filepath.Join(t.TempDir(), "scratch.db")
	if code, _, errOut := run(t, db, "seed", "-unplaced"); code != 0 {
		t.Fatalf("seed: %s", errOut)
	}
	if code, out, errOut := run(t, db, "place", "--all"); code != 0 || !strings.Contains(out, "queued 0 shared entries") {
		t.Fatalf("place --all after loading: code=%d out=%q err=%q", code, out, errOut)
	}
	s, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE jobs SET state = 'failed' WHERE kind = 'place'`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if code, out, errOut := run(t, db, "place", "--all"); code != 0 || !strings.Contains(out, "queued 58 shared entries") {
		t.Fatalf("place --all after failures: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, _ := run(t, db, "place", "-all"); code != 0 || !strings.Contains(out, "queued 0 ") {
		t.Fatalf("second place --all: code=%d out=%q", code, out)
	}
}

// refresh queues job refresh: --all for every stale thread with none queued
// or running (a placed load leaves all 8 stale), -thread for one, unless it
// is up to date or already queued.
func TestRefresh(t *testing.T) {
	db := filepath.Join(t.TempDir(), "scratch.db")
	if code, _, errOut := run(t, db, "seed"); code != 0 {
		t.Fatalf("seed: %s", errOut)
	}
	if code, out, errOut := run(t, db, "refresh", "-thread", "3"); code != 0 || !strings.Contains(out, "queued job refresh for thread 3") {
		t.Fatalf("refresh -thread 3: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, _ := run(t, db, "refresh", "-thread", "3"); code != 0 || !strings.Contains(out, "already has a refresh queued") {
		t.Fatalf("second refresh -thread 3: code=%d out=%q", code, out)
	}
	// 8 stale, thread 3 queued above, and the thread of the dataset's
	// withdrawn entry queued by the withdrawal itself (PRD 10.5 step 3).
	if code, out, errOut := run(t, db, "refresh", "--all"); code != 0 || !strings.Contains(out, "for 6 stale threads") {
		t.Fatalf("refresh --all: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, _, errOut := run(t, db, "refresh", "-thread", "99"); code != 1 || !strings.Contains(errOut, "no thread 99") {
		t.Fatalf("unknown thread: code=%d err=%q", code, errOut)
	}
	s, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE threads SET stale = 0 WHERE id = 5`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if code, out, _ := run(t, db, "refresh", "-thread", "5"); code != 0 || !strings.Contains(out, "up to date") {
		t.Fatalf("fresh thread: code=%d out=%q", code, out)
	}
}

// NOMISO_MAX_PEOPLE applies on the server shell too.
func TestMaxPeopleOnShell(t *testing.T) {
	db := filepath.Join(t.TempDir(), "nomiso.db")
	t.Setenv("NOMISO_MAX_PEOPLE", "1")
	if code, _, errOut := run(t, db, "bootstrap", "ada", "ada@example.com"); code != 0 {
		t.Fatalf("bootstrap: %d %q", code, errOut)
	}
	if code, _, errOut := run(t, db, "person", "add", "bo", "bo@example.com"); code != 1 ||
		!strings.Contains(errOut, "limit of people is reached: at most 1") || !strings.Contains(errOut, "NOMISO_MAX_PEOPLE") {
		t.Fatalf("add over the limit: code=%d err=%q", code, errOut)
	}
	t.Setenv("NOMISO_MAX_PEOPLE", "none")
	if code, _, errOut := run(t, db, "person", "list"); code != 1 || !strings.Contains(errOut, "NOMISO_MAX_PEOPLE") {
		t.Fatalf("a bad limit must stop the command: code=%d err=%q", code, errOut)
	}
}
