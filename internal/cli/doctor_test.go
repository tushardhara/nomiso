package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// doctorEnv is a computer where everything is set up: signed in, one repo
// with both tools' hooks, Codex trust recorded in a made-up config.toml,
// the launchd job written and "loaded", and claude on its PATH. Tests break
// one thing at a time.
type doctorEnv struct {
	*hookEnv
	srv   *httptest.Server
	creds *FileStore
	codex string // the fake CODEX_HOME
}

func newDoctorEnv(t *testing.T) *doctorEnv {
	t.Helper()
	return newDoctorEnvOn(t, "darwin")
}

// newDoctorEnvOn is newDoctorEnv on goos, whose scheduler it installs.
func newDoctorEnvOn(t *testing.T, goos string) *doctorEnv {
	t.Helper()
	d := &doctorEnv{hookEnv: newHookEnv(t)}
	d.goos = goos
	d.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/me" || r.Header.Get("Authorization") != "Bearer tok-ada" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"name":"Ada","email":"ada@example.com","scopes":["read","write"]}`)
	}))
	t.Cleanup(d.srv.Close)
	d.creds = &FileStore{Path: filepath.Join(d.home, "config", "nomiso", "credentials.json")}
	if err := d.creds.Save(context.Background(), Credentials{Server: d.srv.URL, Resource: d.srv.URL + "/mcp",
		TokenEndpoint: d.srv.URL + "/token", ClientID: "cli", AccessToken: "tok-ada", RefreshToken: "r1",
		Expiry: d.clock.now().Add(365 * 24 * time.Hour), Scope: "read write"}); err != nil {
		t.Fatal(err)
	}
	d.getenv["PATH"] = d.fakeClaude() + ":/usr/bin:/bin"
	d.codex = filepath.Join(d.home, "codex-home")
	d.getenv["CODEX_HOME"] = d.codex
	d.mustRun("hook", "install", "--repo", d.repo)
	d.mustRun("schedule", "install")
	d.codexConfig(true, "stop", "session_end")
	return d
}

// codexConfig writes config.toml as Codex does: the project's trust, then
// a hooks.state table per trusted hook (both made up).
func (d *doctorEnv) codexConfig(trusted bool, events ...string) {
	d.t.Helper()
	var b strings.Builder
	b.WriteString("model = \"a-model\"\n\n[projects.\"/elsewhere/other\"]\ntrust_level = \"trusted\"\n\n")
	if trusted {
		fmt.Fprintf(&b, "[projects.%q]\ntrust_level = \"trusted\"\n\n", realPath(d.repo))
	}
	b.WriteString("[hooks.state]\n\n")
	file := filepath.Join(realPath(d.repo), ".codex", "hooks.json")
	for _, ev := range events {
		fmt.Fprintf(&b, "[hooks.state.%q]\ntrusted_hash = \"sha256:%s\"\n\n", file+":"+ev+":0:0", strings.Repeat("ab", 32))
	}
	writeFile(d.t, filepath.Join(d.codex, "config.toml"), b.String())
}

func (d *doctorEnv) doctor(args ...string) (int, string) {
	d.t.Helper()
	d.stdout.Reset()
	d.stderr.Reset()
	e := d.env()
	e.Creds = d.creds
	code := Run(d.t.Context(), append([]string{"doctor"}, args...), e)
	return code, d.stdout.String()
}

func expect(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("doctor output lacks %q:\n%s", w, out)
		}
	}
}

func TestDoctorHealthy(t *testing.T) {
	d := newDoctorEnv(t)
	// A computer in use: a capture and a flush have written checkpoints,
	// locks, the log and the spool, all of which doctor's permission check
	// walks.
	tr := d.transcript("h.jsonl", ccUser("hi"), ccAssistant("hello"))
	d.run(claudeStop(sess, tr, d.repo, "hello"), "capture", "--source", "claude-code")
	d.mustRun("flush")
	code, out := d.doctor()
	if code != 0 || strings.Contains(out, "FAIL") || strings.Contains(out, "warn ") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	root := realPath(d.repo)
	expect(t, out,
		"ok    Signed in to "+d.srv.URL+" as Ada <ada@example.com> (scope: read write); the server answers.",
		"ok    Capture is on.",
		"ok    "+root+" is opted in; its captures are shared with the team at once.",
		"ok    Claude Code: hooks for Stop and SessionEnd in "+filepath.Join(root, ".claude", "settings.local.json"),
		"note  Claude Code: nomiso cannot see whether you accepted the workspace trust dialog",
		"ok    Codex: "+root+" is a trusted project.",
		"ok    Codex: the nomiso Stop hook was trusted.",
		"ok    Codex: the nomiso SessionEnd hook was trusted.",
		"ok    The summariser claude is ",
		"ok    The launchd job local.nomiso.flush is loaded",
		"ok    The launchd job's PATH finds the summariser",
		"ok    The queue holds 1 session (1 new chunk, 0 summarised and waiting to upload)",
		"ok    Nothing is parked.",
		"ok    Every hook in the last 7 days found its transcript.",
		"ok    Local files are private to you",
		"Capture is set up and nothing is waiting on you.")
	if strings.Contains(out, "Other users") {
		t.Fatalf("a used setup has files others can read:\n%s", out)
	}
	if got := d.launchctl[len(d.launchctl)-1]; got[0] != "print" || got[1] != guiDomain()+"/"+scheduleLabel {
		t.Errorf("launchctl %q", got)
	}
}

// Nothing set up at all: every gap is named with its fix.
func TestDoctorNothingSetUp(t *testing.T) {
	h := newHookEnv(t)
	h.getenv["PATH"] = "/nonexistent"
	h.stdout.Reset()
	e := h.env()
	e.Creds = &FileStore{Path: filepath.Join(h.home, "none.json")}
	code := Run(t.Context(), []string{"doctor"}, e)
	out := h.stdout.String()
	if code != 1 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	expect(t, out,
		"FAIL  Not signed in on this computer", "Fix: nomiso login --server",
		"FAIL  No repo is opted in to capture", "Fix: nomiso hook install --repo PATH",
		`FAIL  The summariser "claude" is not found on this terminal's PATH.`,
		"FAIL  No launchd job", "Fix: nomiso schedule install",
		"problems to fix")
}

func TestDoctorFindsBrokenSetups(t *testing.T) {
	for _, tc := range []struct {
		name    string
		breakIt func(d *doctorEnv)
		want    []string
	}{
		{"server down", func(d *doctorEnv) { d.srv.Close() },
			[]string{"FAIL  Cannot reach http://127.0.0.1"}},
		{"sign-in refused", func(d *doctorEnv) {
			c, _ := d.creds.Load(context.Background())
			c.AccessToken, c.Expiry = "tok-old", d.clock.now().Add(-time.Hour)
			d.creds.Save(context.Background(), c)
		}, []string{"FAIL  Checking the sign-in", "refreshing the sign-in"}},
		{"binary gone", func(d *doctorEnv) { os.Remove(d.exe) },
			[]string{"FAIL  Claude Code: the hooks run " + shimMark, "a link to", "which is missing or not executable",
				"FAIL  Codex: the hooks run", "FAIL  The launchd job runs"}},
		{"codex untrusted", func(d *doctorEnv) { d.codexConfig(false, "stop") },
			[]string{"FAIL  Codex: " + rootMark + " is not a trusted project", "FAIL  Codex: the nomiso SessionEnd hook is not reviewed yet",
				"ok    Codex: the nomiso Stop hook was trusted."}},
		{"codex never run", func(d *doctorEnv) { os.RemoveAll(d.codex) },
			[]string{"FAIL  Codex: " + rootMark + " is not trusted, and the nomiso hooks are not reviewed"}},
		{"codex hook turned off", func(d *doctorEnv) {
			p := filepath.Join(d.codex, "config.toml")
			s := readFile(d.t, p)
			s = strings.Replace(s, `:stop:0:0"]`, ":stop:0:0\"]\nenabled = false", 1)
			writeFile(d.t, p, s)
		}, []string{"FAIL  Codex: the nomiso Stop hook is turned off in /hooks."}},
		{"hook removed by hand", func(d *doctorEnv) {
			p := filepath.Join(d.repo, ".codex", "hooks.json")
			raw, _ := os.ReadFile(p)
			out, _, _, _ := removeHooks(raw, []string{"Stop"}, []string{captureCommand(d.paths.shimPath(), toolCodex)})
			os.WriteFile(p, out, 0o644)
		}, []string{"FAIL  Codex: the nomiso hook for Stop is missing from", "Fix: nomiso hook install --repo"}},
		{"settings file gone", func(d *doctorEnv) { os.Remove(filepath.Join(d.repo, ".claude", "settings.local.json")) },
			[]string{"FAIL  Claude Code: the hook file", "is not found."}},
		{"repo gone", func(d *doctorEnv) {
			os.RemoveAll(d.repo)
		}, []string{"FAIL  " + rootMark + " is opted in, but it is gone.", "Fix: nomiso hook uninstall --repo " + rootMark}},
		{"job not loaded", func(d *doctorEnv) { d.launchRC["print"] = 113 },
			[]string{"FAIL  The launchd job local.nomiso.flush is written but not loaded"}},
		{"job PATH lacks claude", func(d *doctorEnv) {
			d.getenv["PATH"] = "/usr/bin:/bin"
			d.mustRun("schedule", "install")
			d.getenv["PATH"] = d.fakeClaude()
		}, []string{`FAIL  The launchd job's PATH does not find the summariser "claude"`}},
		{"paused", func(d *doctorEnv) { d.mustRun("pause", "--for", "2h") },
			[]string{"warn  Capture is paused until", "Fix: nomiso resume"}},
		{"paused until resumed", func(d *doctorEnv) { d.mustRun("pause") },
			[]string{"warn  Capture is paused until you resume it"}},
		{"pause ran out", func(d *doctorEnv) {
			d.mustRun("pause", "--for", "1h")
			d.clock.advance(2 * time.Hour)
		}, []string{"ok    Capture is on."}},
		{"pause file unreadable", func(d *doctorEnv) {
			writeFile(d.t, d.paths.pausedFile(), "not json")
		}, []string{"FAIL  " + stateMark + "/paused cannot be read, so capture counts as paused (it fails closed).", "Fix: nomiso resume"}},
		{"open permissions", func(d *doctorEnv) { os.Chmod(d.paths.reposFile(), 0o644) },
			[]string{"warn  Other users of this computer can read:", "repos.json (0644)", "chmod -R go-rwx"}},
		{"old queue", func(d *doctorEnv) {
			tr := d.transcript("q.jsonl", ccUser("hi"))
			d.run(claudeStop(sess, tr, d.repo, "x"), "capture")
			old := d.clock.now().Add(-48 * time.Hour)
			for _, n := range d.spoolFiles(".chunk") {
				os.Chtimes(filepath.Join(d.paths.spool(), n), old, old)
			}
		}, []string{"warn  The queue holds 1 session (1 new chunk, 0 summarised and waiting to upload); the oldest is 48h0m0s old."}},
		{"missing transcripts", func(d *doctorEnv) {
			d.run(claudeStop(sess, filepath.Join(d.home, "gone.jsonl"), d.repo, "the reply"), "capture")
		}, []string{"warn  1 hook in the last 7 days found no transcript"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDoctorEnv(t)
			// The table names paths before they exist: fill them in.
			r := strings.NewReplacer(shimMark, d.paths.shimPath(), rootMark, realPath(d.repo), stateMark, d.paths.state)
			want := make([]string, len(tc.want))
			for i, w := range tc.want {
				want[i] = r.Replace(w)
			}
			tc.breakIt(d)
			code, out := d.doctor()
			if strings.Contains(strings.Join(want, ""), "FAIL") != (code == 1) {
				t.Errorf("exit %d", code)
			}
			expect(t, out, want...)
		})
	}
}

// Placeholders for paths the table above names before each test's
// directories exist.
const (
	shimMark  = "\x00shim\x00"
	rootMark  = "\x00root\x00"
	stateMark = "\x00state\x00"
)

func TestDoctorParked(t *testing.T) {
	d := newDoctorEnv(t)
	writeFile(t, filepath.Join(d.paths.parked(), "x.chunk"), "transcript text")
	if err := writeJSON(filepath.Join(d.paths.parked(), "x.parked.json"), parkedNote{Reason: "summariser output was not JSON after one repair",
		Parked: d.clock.now(), Files: []string{"x.chunk"}}); err != nil {
		t.Fatal(err)
	}
	os.Chmod(filepath.Join(d.paths.parked(), "x.chunk"), 0o600)
	code, out := d.doctor()
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	expect(t, out, "warn  1 segment is parked and will not be uploaded; nomiso flush deletes each 30 days after it was parked:",
		"summariser output was not JSON after one repair",
		"(deleted after "+d.clock.now().Add(keepParked).Local().Format("2 Jan")+")",
		"nomiso doctor --clean-parked deletes them now")
	code, out = d.doctor("--clean-parked")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	expect(t, out, "Deleted 1 parked file from", "ok    Nothing is parked.")
	if des, err := os.ReadDir(d.paths.parked()); err != nil || len(des) != 0 {
		t.Fatalf("parked directory after --clean-parked: %v %v", des, err)
	}
	if code, _ := d.doctor("--clean"); code != 2 {
		t.Errorf("bad flag: exit %d", code)
	}
}

func TestTOMLTables(t *testing.T) {
	raw := `# a comment
model = "m" # trailing
[projects."/Users/ada/src/app"]
trust_level = "trusted"
[projects.'/literal/path']
trust_level = 'untrusted'
[hooks.state."/a b/.codex/hooks.json:stop:1:0"]
enabled = false
trusted_hash = "sha256:00"
[hooks.state]
"/c/.codex/hooks.json:session_end:0:0".trusted_hash = "sha256:\u0041\"x"
[[array.of.tables]]
ignored = "x"
[tui]
list = ["a", "b"]
multi = """
`
	tables := tomlTables([]byte(raw))
	for _, tc := range []struct {
		table []string
		key   string
		want  string
	}{
		{nil, "model", "m"},
		{[]string{"projects", "/Users/ada/src/app"}, "trust_level", "trusted"},
		{[]string{"projects", "/literal/path"}, "trust_level", "untrusted"},
		{[]string{"hooks", "state", "/a b/.codex/hooks.json:stop:1:0"}, "enabled", "false"},
		{[]string{"hooks", "state", "/a b/.codex/hooks.json:stop:1:0"}, "trusted_hash", "sha256:00"},
		{[]string{"hooks", "state", "/c/.codex/hooks.json:session_end:0:0"}, "trusted_hash", `sha256:A"x`},
	} {
		if got := tables[tomlKey(tc.table...)][tc.key]; got != tc.want {
			t.Errorf("%q %s = %q, want %q", tc.table, tc.key, got, tc.want)
		}
	}
	if _, ok := tables[tomlKey("array", "of", "tables")]; ok {
		t.Error("an array of tables was read as a table")
	}
	if _, ok := tables[tomlKey("tui")]["list"]; ok {
		t.Error("an array value was read")
	}
}
