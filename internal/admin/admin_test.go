package admin

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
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
	if code != 0 || !strings.Contains(out, "ada") || !strings.Contains(out, "enabled") || !strings.Contains(out, "never") {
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

func TestUsageErrors(t *testing.T) {
	db := filepath.Join(t.TempDir(), "nomiso.db")
	for _, args := range [][]string{
		{},
		{"person"},
		{"person", "add", "ada"},
		{"person", "remove", "ada"},
		{"people", "list"},
		{"person", "list", "extra"},
	} {
		if code, _, errOut := run(t, db, args...); code != 2 || !strings.Contains(errOut, "usage:") {
			t.Errorf("%v: code=%d err=%q", args, code, errOut)
		}
	}
}
