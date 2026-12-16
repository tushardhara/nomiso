package admin

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// With NOMISO_REQUIRE_DB=1 nothing but restore, import and seed creates a
// missing database: a server whose backup was not restored refuses instead
// of starting empty.
func TestRequireDB(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "nomiso.db")
	run := func(v string, args ...string) (int, string) {
		var out, errOut bytes.Buffer
		code := runWith(context.Background(), append([]string{"-db", db}, args...), &out, &errOut, time.Now,
			func(k string) string {
				if k == EnvRequireDB {
					return v
				}
				return ""
			})
		return code, errOut.String()
	}
	if code, errOut := run("1", "person", "list"); code != 1 || !strings.Contains(errOut, "no database at") {
		t.Fatalf("person list on a missing database: %d %q", code, errOut)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("a database was created: %v", err)
	}
	if err := os.WriteFile(db, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, errOut := run("1", "person", "list"); code != 1 || !strings.Contains(errOut, "missing or empty") {
		t.Fatalf("person list on a zero-byte file: %d %q", code, errOut)
	}
	if err := os.Remove(db); err != nil {
		t.Fatal(err)
	}
	if code, errOut := run("yes", "person", "list"); code != 1 || !strings.Contains(errOut, "want 1 or 0") {
		t.Fatalf("bad value: %d %q", code, errOut)
	}
	// Without the setting, as before, the command creates it.
	if code, errOut := run("", "person", "list"); code != 0 {
		t.Fatalf("person list without the setting: %d %q", code, errOut)
	}
	if code, errOut := run("1", "person", "list"); code != 0 {
		t.Fatalf("person list on an existing database: %d %q", code, errOut)
	}
	if err := CheckExists(filepath.Join(dir, "missing.db"), func(string) string { return "0" }); err != nil {
		t.Fatal(err)
	}
}
