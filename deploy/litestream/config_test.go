// Package litestream holds tests for the Litestream configuration next to
// them (litestream.yml). There is no Go code here, only checks that the file
// keeps its promises: every secret and site value comes from the
// environment, retention is 30 days, and Litestream itself accepts the file.
package litestream

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const configFile = "litestream.yml"

// envOnly are the keys whose value must be a single ${VAR} reference, never
// a literal: credentials, the bucket and endpoint, the database path, and the
// heartbeat URL.
var envOnly = map[string]bool{
	"access-key-id":     true,
	"secret-access-key": true,
	"bucket":            true,
	"endpoint":          true,
	"heartbeat-url":     true,
	"- path":            true, // the database path (a dbs list item)
}

var envRef = regexp.MustCompile(`^\$\{[A-Z][A-Z0-9_]*\}$`)

func TestConfigTakesSecretsFromEnvironment(t *testing.T) {
	f, err := os.Open(configFile)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !envOnly[key] {
			continue
		}
		seen[key] = true
		if !envRef.MatchString(value) {
			t.Errorf("line %d: %s must be a ${VAR} reference, got %q", n, key, value)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	for k := range envOnly {
		if !seen[k] {
			t.Errorf("%s not found in %s", k, configFile)
		}
	}
}

func TestConfigKeepsThirtyDays(t *testing.T) {
	b, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	// PRD 10.6: backups 30 days. Litestream durations have no day unit.
	if !regexp.MustCompile(`(?m)^snapshot:\n(?:  .*\n)*?  retention: 720h$`).Match(b) {
		t.Errorf("%s: snapshot.retention is not 720h (30 days)", configFile)
	}
}

// validate runs `litestream databases` on path with placeholder values for
// every variable. Litestream only warns about an unknown key, so a warning
// fails here too.
func validate(t *testing.T, bin, path string) error {
	t.Helper()
	cmd := exec.Command(bin, "databases", "-config", path)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"NOMISO_DB=/var/lib/nomiso/nomiso.db",
		"R2_BUCKET=example",
		"R2_ENDPOINT=example.r2.cloudflarestorage.com",
		"R2_ACCESS_KEY_ID=example",
		"R2_SECRET_ACCESS_KEY=example",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return &validateError{out: out, err: err}
	}
	if bytes.Contains(out, []byte("unrecognized or duplicate key")) {
		return &validateError{out: out}
	}
	if !bytes.Contains(out, []byte("/var/lib/nomiso/nomiso.db")) || !bytes.Contains(out, []byte("s3")) {
		return &validateError{out: out}
	}
	return nil
}

type validateError struct {
	out []byte
	err error
}

func (e *validateError) Error() string {
	if e.err != nil {
		return e.err.Error() + ": " + string(e.out)
	}
	return "litestream did not accept the file cleanly: " + string(e.out)
}

// TestLitestreamAcceptsConfig runs only where the litestream binary is on
// PATH (make backup-test needs it; make check does not).
func TestLitestreamAcceptsConfig(t *testing.T) {
	bin, err := exec.LookPath("litestream")
	if err != nil {
		t.Skip("litestream not on PATH; install it to run this check (docs/BACKUP.md)")
	}
	if err := validate(t, bin, configFile); err != nil {
		t.Fatal(err)
	}

	// The check must catch what Litestream lets through with a warning.
	b, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	typo := filepath.Join(t.TempDir(), "typo.yml")
	if err := os.WriteFile(typo, bytes.Replace(b, []byte("  retention: 720h"), []byte("  retension: 720h"), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validate(t, bin, typo); err == nil {
		t.Error("a misspelt key passed the check")
	}
}
