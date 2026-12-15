package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The launchd tests write the plist under a temporary HOME and record the
// launchctl calls; nothing is loaded.

func (h *hookEnv) plist() string {
	return filepath.Join(h.home, "Library", "LaunchAgents", scheduleLabel+".plist")
}

// fakeClaude puts an executable named claude in a directory of its own and
// returns that directory.
func (h *hookEnv) fakeClaude() string {
	h.t.Helper()
	return filepath.Dir(h.fakeBinary("tools/claude-bin/claude"))
}

func TestScheduleInstall(t *testing.T) {
	h := newHookEnv(t)
	claudeDir := h.fakeClaude()
	h.getenv["PATH"] = strings.Join([]string{"relative/bin", claudeDir, "/usr/bin", claudeDir + "/", ""}, ":")
	h.getenv["CLAUDE_CONFIG_DIR"] = filepath.Join(h.home, "claude-config")
	out := h.mustRun("schedule", "install")
	shim := h.paths.shimPath()
	for _, want := range []string{"every 15 minutes and at login", shim + " is a link to " + h.exe, "The summariser claude is found on the job's PATH"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	uid := strconv.Itoa(os.Getuid())
	want := [][]string{{"bootout", "gui/" + uid + "/" + scheduleLabel}, {"bootstrap", "gui/" + uid, h.plist()}}
	if !slices.EqualFunc(h.launchctl, want, slices.Equal) {
		t.Fatalf("launchctl calls %q, want %q", h.launchctl, want)
	}
	program, env, err := readJob(h.plist())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(program, []string{shim, "flush"}) {
		t.Fatalf("ProgramArguments %q", program)
	}
	wantPath := claudeDir + ":/usr/bin:/bin:/usr/sbin:/sbin"
	if env["PATH"] != wantPath {
		t.Errorf("PATH %q, want %q", env["PATH"], wantPath)
	}
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", EnvCredentials, "CLAUDE_CONFIG_DIR"} {
		if env[k] != h.getenv[k] || env[k] == "" {
			t.Errorf("%s = %q, want %q", k, env[k], h.getenv[k])
		}
	}
	raw := readFile(t, h.plist())
	for _, want := range []string{"<key>StartInterval</key>\n\t<integer>900</integer>", "<key>RunAtLoad</key>\n\t<true/>",
		"<key>StandardOutPath</key>\n\t<string>" + h.paths.launchdLog() + "</string>", "<string>Background</string>"} {
		if !strings.Contains(raw, want) {
			t.Errorf("plist lacks %q:\n%s", want, raw)
		}
	}
	if fi, err := os.Stat(h.paths.launchdLog()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("log: %v %v", fi, err)
	}
	plutilLint(t, h.plist())

	// Again with another interval: the job is replaced (bootout, bootstrap).
	h.launchctl = nil
	h.mustRun("schedule", "install", "--every", "30m")
	if !strings.Contains(readFile(t, h.plist()), "<integer>1800</integer>") || len(h.launchctl) != 2 {
		t.Fatalf("reinstall: %q\n%s", h.launchctl, readFile(t, h.plist()))
	}

	h.launchctl = nil
	out = h.mustRun("schedule", "uninstall")
	if _, err := os.Stat(h.plist()); !os.IsNotExist(err) {
		t.Fatalf("plist left: %v", err)
	}
	if len(h.launchctl) != 1 || h.launchctl[0][0] != "bootout" || !strings.Contains(out, "Stopped the launchd job") {
		t.Fatalf("uninstall: %q %s", h.launchctl, out)
	}
}

// Values are escaped as XML, and the result is a valid property list.
func TestSchedulePlistEscapes(t *testing.T) {
	h := newHookEnv(t)
	h.getenv["XDG_STATE_HOME"] = filepath.Join(h.home, "state <&> 'x'")
	h.paths.state = filepath.Join(h.getenv["XDG_STATE_HOME"], "nomiso")
	h.getenv["PATH"] = h.fakeClaude()
	h.mustRun("schedule", "install")
	program, env, err := readJob(h.plist())
	if err != nil {
		t.Fatal(err)
	}
	if program[0] != h.paths.shimPath() || env["XDG_STATE_HOME"] != h.getenv["XDG_STATE_HOME"] {
		t.Fatalf("round trip: %q %q", program, env)
	}
	if strings.Contains(readFile(t, h.plist()), "<&>") {
		t.Fatal("unescaped value in the plist")
	}
	plutilLint(t, h.plist())
}

func TestScheduleWarnsAndRefuses(t *testing.T) {
	h := newHookEnv(t)
	h.getenv["PATH"] = "/nonexistent"
	out := h.mustRun("schedule", "install")
	if !strings.Contains(out, `Warning: the summariser "claude" is not on this PATH`) {
		t.Fatalf("no warning:\n%s", out)
	}
	h.launchRC["bootstrap"] = 5
	defer func(d time.Duration) { bootstrapRetry = d }(bootstrapRetry)
	bootstrapRetry = time.Millisecond
	if code := h.nomiso("schedule", "install"); code != 1 || !strings.Contains(h.stderr.String(), "launchctl bootstrap failed (exit 5)") {
		t.Fatalf("failed bootstrap: exit %d %s", code, h.stderr)
	}
	for _, args := range [][]string{{"schedule", "install", "--every", "10s"}, {"schedule", "install", "--every"}, {"schedule", "load"}, {"schedule"}} {
		if code := h.nomiso(args...); code != 1 {
			t.Errorf("%q: exit %d", args, code)
		}
	}
	h.goos = "windows"
	if code := h.nomiso("schedule", "install"); code != 1 || !strings.Contains(h.stderr.String(), "windows is not supported") {
		t.Fatalf("windows: exit %d %s", code, h.stderr)
	}
}

func plutilLint(t *testing.T, path string) {
	t.Helper()
	plutil, err := exec.LookPath("plutil")
	if err != nil {
		t.Log("no plutil here; plist not linted")
		return
	}
	if out, err := exec.Command(plutil, "-lint", path).CombinedOutput(); err != nil {
		t.Fatalf("plutil -lint: %v\n%s", err, out)
	}
}
