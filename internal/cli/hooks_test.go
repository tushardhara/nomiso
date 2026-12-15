package cli

import (
	"bytes"
	"context"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata/hooks")

// The hook tests run in a temporary HOME with temporary XDG directories and
// repos: nothing here reads or writes the real ~/.claude, ~/.codex,
// ~/Library/LaunchAgents, ~/.config/systemd/user or ~/.config/nomiso.

type hookEnv struct {
	*capEnv
	exe       string // the fake nomiso binary that "runs" install
	launchctl [][]string
	launchRC  map[string]int // exit code per launchctl subcommand
	systemctl [][]string     // what was asked of systemctl --user
	systemRC  map[string]int // exit code per systemctl subcommand
	systemErr error          // set: systemctl cannot run at all
	goos      string
}

func newHookEnv(t *testing.T) *hookEnv {
	t.Helper()
	c := newCapEnv(t)
	os.Remove(c.paths.reposFile()) // newCapEnv opts its repo in; these tests start with none
	c.getenv["HOME"] = c.home
	t.Setenv("HOME", c.home) // in case anything asks the OS
	h := &hookEnv{capEnv: c, launchRC: map[string]int{}, systemRC: map[string]int{}, goos: "darwin"}
	h.exe = h.fakeBinary("opt/nomiso/bin/nomiso")
	return h
}

func (h *hookEnv) fakeBinary(rel string) string {
	h.t.Helper()
	p := filepath.Join(h.home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		h.t.Fatal(err)
	}
	return p
}

func (h *hookEnv) env() Env {
	e := h.capEnv.env(nil)
	e.Executable = func() (string, error) { return h.exe, nil }
	e.GOOS = h.goos
	e.Launchctl = func(_ context.Context, args ...string) ([]byte, int, error) {
		h.launchctl = append(h.launchctl, args)
		return nil, h.launchRC[args[0]], nil
	}
	e.Systemctl = func(_ context.Context, args ...string) ([]byte, int, error) {
		h.systemctl = append(h.systemctl, args)
		if h.systemErr != nil {
			return nil, -1, h.systemErr
		}
		return []byte("systemctl said no"), h.systemRC[args[0]], nil
	}
	return e
}

func (h *hookEnv) nomiso(args ...string) int {
	h.t.Helper()
	h.stdout.Reset()
	h.stderr.Reset()
	return Run(h.t.Context(), args, h.env())
}

func (h *hookEnv) mustRun(args ...string) string {
	h.t.Helper()
	if code := h.nomiso(args...); code != 0 {
		h.t.Fatalf("nomiso %v: exit %d\nstdout: %s\nstderr: %s", args, code, h.stdout, h.stderr)
	}
	return h.stdout.String()
}

func (h *hookEnv) repos() optIn {
	h.t.Helper()
	o, err := loadOptIn(h.paths)
	if err != nil {
		h.t.Fatal(err)
	}
	return o
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	return readFile(t, filepath.Join("testdata", "hooks", name))
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", "hooks", name)
	if *update {
		if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if want := readFile(t, p); got != want {
		t.Errorf("%s differs (go test -run %s -update rewrites it)\n--- got ---\n%s\n--- want ---\n%s", name, t.Name(), got, want)
	}
}

// Adding nomiso's entries keeps every other key, value and hook as written
// (numbers, "&&", key order, unknown keys), appends nomiso's group after
// the others, is idempotent, and removing them gives back the same bytes.
func TestHookFileMergeGolden(t *testing.T) {
	for _, tc := range []struct{ in, out, cmd string }{
		{"claude_settings.json", "claude_settings.golden", "/home/ada/.local/state/nomiso/bin/nomiso capture --source claude-code"},
		{"codex_hooks.json", "codex_hooks.golden", "/home/ada/.local/state/nomiso/bin/nomiso capture --source codex"},
	} {
		t.Run(tc.in, func(t *testing.T) {
			orig := []byte(fixture(t, tc.in))
			merged, changed, err := addHooks(orig, hookEvents, tc.cmd)
			if err != nil || !changed {
				t.Fatalf("addHooks: changed %v, %v", changed, err)
			}
			golden(t, tc.out, string(merged))
			again, changed, err := addHooks(merged, hookEvents, tc.cmd)
			if err != nil || changed || !bytes.Equal(again, merged) {
				t.Fatalf("second add changed the file (%v, %v)", changed, err)
			}
			back, changed, empty, err := removeHooks(merged, hookEvents, []string{tc.cmd})
			if err != nil || !changed || empty {
				t.Fatalf("removeHooks: changed %v, empty %v, %v", changed, empty, err)
			}
			if !bytes.Equal(back, orig) {
				t.Fatalf("uninstall did not restore the original:\n%s", back)
			}
			// nomiso's group comes after the existing Stop group, so Codex's
			// positions (and trust) of other hooks stay as they were.
			_, hooks, _ := hooksOf(merged)
			if g, i, ok := hookPosition(hooks, "Stop", tc.cmd); !ok || g != 1 || i != 0 {
				t.Fatalf("Stop position %d:%d %v", g, i, ok)
			}
			if g, _, ok := hookPosition(hooks, "SessionEnd", tc.cmd); !ok || g != 0 {
				t.Fatalf("SessionEnd position %d %v", g, ok)
			}
		})
	}
}

func TestHookFileEdgeCases(t *testing.T) {
	cmd := "/x/nomiso capture --source codex"
	// A new (or empty) file gets two-space indentation and a newline; removing
	// everything leaves an empty object.
	for _, orig := range []string{"", "  \n"} {
		out, changed, err := addHooks([]byte(orig), hookEvents, cmd)
		if err != nil || !changed || !strings.HasPrefix(string(out), "{\n  \"hooks\": {\n    \"Stop\": [") || !strings.HasSuffix(string(out), "}\n") {
			t.Fatalf("new file: %v %v\n%s", changed, err, out)
		}
		back, _, empty, err := removeHooks(out, hookEvents, []string{cmd})
		if err != nil || !empty || string(back) != "{}\n" {
			t.Fatalf("emptied file %q empty %v %v", back, empty, err)
		}
	}
	// A group that holds nomiso's handler and someone else's keeps theirs.
	shared := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"` + cmd + `"},{"type":"command","command":"say done"}]}]}}`
	out, changed, empty, err := removeHooks([]byte(shared), hookEvents, []string{cmd})
	if err != nil || !changed || empty || strings.Contains(string(out), "nomiso") || !strings.Contains(string(out), "say done") {
		t.Fatalf("shared group: %s %v %v %v", out, changed, empty, err)
	}
	// Shapes nomiso does not understand are refused, not overwritten.
	for _, bad := range []string{`{"hooks": []}`, `{"hooks": {"Stop": {}}}`, `[1]`, `{"a": 1} x`, `{"a":`} {
		if _, _, err := addHooks([]byte(bad), hookEvents, cmd); err == nil {
			t.Errorf("addHooks accepted %q", bad)
		}
	}
	// A group that is not an object is kept as it is.
	odd := `{"hooks":{"Stop":["not a group"]}}`
	out, _, err = addHooks([]byte(odd), hookEvents, cmd)
	if err != nil || !strings.Contains(string(out), `"not a group"`) {
		t.Fatalf("odd group: %s %v", out, err)
	}
}

func TestShellQuoteAndFirstWord(t *testing.T) {
	for _, p := range []string{"/Users/ada/.local/state/nomiso/bin/nomiso", "/Users/Ada Lovelace/bin/nomiso", "/tmp/it's/nomiso", "/a/$HOME/`x`"} {
		cmd := captureCommand(p, toolCodex)
		if got := firstWord(cmd); got != p {
			t.Errorf("firstWord(%q) = %q, want %q", cmd, got, p)
		}
		if strings.ContainsAny(p, " '$`") && !strings.HasPrefix(cmd, "'") {
			t.Errorf("%q not quoted: %q", p, cmd)
		}
	}
	if q := shellQuote("/Users/ada/x"); q != "/Users/ada/x" {
		t.Errorf("a plain path was quoted: %q", q)
	}
}

// Install merges into existing files in the main checkout, records what it
// added, keeps both files out of git through info/exclude, and is
// idempotent; uninstall gives back every file as it was.
func TestHookInstallAndUninstall(t *testing.T) {
	h := newHookEnv(t)
	claudeFile := filepath.Join(h.repo, ".claude", "settings.local.json")
	codexFile := filepath.Join(h.repo, ".codex", "hooks.json")
	exclude := filepath.Join(h.repo, ".git", "info", "exclude")
	claudeOrig, codexOrig := fixture(t, "claude_settings.json"), fixture(t, "codex_hooks.json")
	excludeOrig := "# git ls-files --others --exclude-from=.git/info/exclude\n*.swp\n"
	writeFile(t, claudeFile, claudeOrig)
	writeFile(t, codexFile, codexOrig)
	writeFile(t, exclude, excludeOrig)
	if err := os.Chmod(claudeFile, 0o600); err != nil {
		t.Fatal(err)
	}

	out := h.mustRun("hook", "install", "--repo", filepath.Join(h.repo))
	shim := h.paths.shimPath()
	if target, err := os.Readlink(shim); err != nil || target != h.exe {
		t.Fatalf("shim %s -> %q, %v; want %s", shim, target, err, h.exe)
	}
	for _, want := range []string{"shared with the team at once", "Claude Code: added hooks for Stop and SessionEnd to " + realPath(claudeFile),
		"Codex: added hooks", "trust both nomiso hooks", shim + " capture --source codex", "workspace trust dialog", "nomiso schedule install"} {
		if !strings.Contains(out, want) {
			t.Errorf("install output lacks %q:\n%s", want, out)
		}
	}
	claudeMerged, codexMerged := readFile(t, claudeFile), readFile(t, codexFile)
	if !strings.Contains(claudeMerged, `"command": "`+shim+` capture --source claude-code"`) ||
		!strings.Contains(claudeMerged, "afplay /System/Library/Sounds/Glass.aiff && echo '<done>'") {
		t.Fatalf("claude settings:\n%s", claudeMerged)
	}
	if !strings.Contains(codexMerged, shim+" capture --source codex") || !strings.Contains(codexMerged, "./scripts/lint.sh && ./scripts/notify.sh") {
		t.Fatalf("codex hooks:\n%s", codexMerged)
	}
	if fi, _ := os.Stat(claudeFile); fi.Mode().Perm() != 0o600 {
		t.Errorf("settings file mode %04o, want the original 0600", fi.Mode().Perm())
	}
	if ex := readFile(t, exclude); ex != excludeOrig+"/.claude/settings.local.json\n/.codex/hooks.json\n" {
		t.Fatalf("exclude:\n%s", ex)
	}
	o := h.repos()
	if len(o.Repos) != 1 || o.Repos[0].Root != realPath(h.repo) || o.Repos[0].Review || len(o.Repos[0].Hooks) != 2 {
		t.Fatalf("repos.json: %+v", o)
	}
	for _, r := range o.Repos[0].Hooks {
		if r.CreatedFile || r.CreatedDir || r.ExcludeLine == "" || len(r.Events) != 2 {
			t.Errorf("record %+v", r)
		}
	}

	// Again: nothing changes, not even repos.json's time.
	reposBefore := readFile(t, h.paths.reposFile())
	h.clock.advance(time.Hour)
	h.mustRun("hook", "install", "--repo", h.repo)
	if readFile(t, claudeFile) != claudeMerged || readFile(t, codexFile) != codexMerged ||
		readFile(t, h.paths.reposFile()) != reposBefore || strings.Count(readFile(t, exclude), "/.codex/hooks.json") != 1 {
		t.Fatal("a second install changed a file")
	}

	// The opt-in is the one capture reads.
	tr := h.transcript("c.jsonl", codexMessage("user", "Is the pool too small?"))
	h.run(codexStop(sess, tr, h.repo, "20 is enough."), "capture", "--source", "codex")
	if n := len(h.spoolFiles(".chunk")); n != 1 {
		t.Fatalf("%d chunks captured after install", n)
	}

	out = h.mustRun("hook", "uninstall", "--repo", h.repo)
	if !strings.Contains(out, "no longer opted in") || !strings.Contains(out, "deleted, unsent, at the next nomiso flush") {
		t.Errorf("uninstall output:\n%s", out)
	}
	if readFile(t, claudeFile) != claudeOrig || readFile(t, codexFile) != codexOrig || readFile(t, exclude) != excludeOrig {
		t.Fatalf("uninstall did not restore the files:\n%s\n%s\n%s", readFile(t, claudeFile), readFile(t, codexFile), readFile(t, exclude))
	}
	if fi, _ := os.Stat(claudeFile); fi.Mode().Perm() != 0o600 {
		t.Errorf("settings file mode %04o after uninstall", fi.Mode().Perm())
	}
	if o := h.repos(); len(o.Repos) != 0 {
		t.Fatalf("still opted in: %+v", o)
	}
	out = h.mustRun("hook", "uninstall", "--repo", h.repo)
	if !strings.Contains(out, "nothing to remove") {
		t.Errorf("second uninstall: %s", out)
	}
}

// In a repo without .claude/ and .codex/, install creates both, and
// uninstall deletes them again.
func TestHookInstallCreatesThenRemoves(t *testing.T) {
	h := newHookEnv(t)
	h.mustRun("hook", "install", "--repo", h.repo)
	for _, f := range []string{".claude/settings.local.json", ".codex/hooks.json"} {
		if s := readFile(t, filepath.Join(h.repo, f)); !strings.HasPrefix(s, "{\n  \"hooks\": {\n    \"Stop\": [") {
			t.Fatalf("%s:\n%s", f, s)
		}
	}
	h.mustRun("hook", "uninstall", "--repo", h.repo)
	for _, d := range []string{".claude", ".codex"} {
		if _, err := os.Stat(filepath.Join(h.repo, d)); !os.IsNotExist(err) {
			t.Errorf("%s left behind: %v", d, err)
		}
	}
	if ex := readFile(t, filepath.Join(h.repo, ".git", "info", "exclude")); ex != "" {
		t.Errorf("exclude left with %q", ex)
	}
}

// From a linked worktree, both files go to the main checkout, where Codex
// and Claude Code read them, and the opt-in names the main checkout.
func TestHookInstallFromLinkedWorktree(t *testing.T) {
	h := newHookEnv(t)
	gitdir := filepath.Join(h.repo, ".git", "worktrees", "wt")
	writeFile(t, filepath.Join(gitdir, "commondir"), "../..\n")
	wt := filepath.Join(h.home, "worktrees", "wt")
	writeFile(t, filepath.Join(wt, ".git"), "gitdir: "+gitdir+"\n")
	if err := os.MkdirAll(filepath.Join(wt, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.mustRun("hook", "install", "--repo", filepath.Join(wt, "pkg"), "--tool", "codex")
	if _, err := os.Stat(filepath.Join(h.repo, ".codex", "hooks.json")); err != nil {
		t.Fatalf("no hooks in the main checkout: %v", err)
	}
	for _, f := range []string{".codex", ".claude"} {
		if _, err := os.Stat(filepath.Join(wt, f)); !os.IsNotExist(err) {
			t.Errorf("%s written in the worktree: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(h.repo, ".claude")); !os.IsNotExist(err) {
		t.Errorf("--tool codex wrote Claude Code settings: %v", err)
	}
	if ex := readFile(t, filepath.Join(h.repo, ".git", "info", "exclude")); ex != "/.codex/hooks.json\n" {
		t.Errorf("exclude %q", ex)
	}
	o := h.repos()
	if len(o.Repos) != 1 || o.Repos[0].Root != realPath(h.repo) || len(o.Repos[0].Hooks) != 1 || o.Repos[0].Hooks[0].Tool != toolCodex {
		t.Fatalf("repos.json %+v", o)
	}
	// Uninstall from the worktree finds the same repo.
	h.mustRun("hook", "uninstall", "--repo", wt)
	if _, err := os.Stat(filepath.Join(h.repo, ".codex")); !os.IsNotExist(err) {
		t.Errorf(".codex left: %v", err)
	}
}

// A checkout deleted while opted in can still be taken off the list.
func TestHookUninstallGoneRepo(t *testing.T) {
	h := newHookEnv(t)
	h.mustRun("hook", "install", "--repo", h.repo)
	root := h.repos().Repos[0].Root
	if err := os.RemoveAll(h.repo); err != nil {
		t.Fatal(err)
	}
	out := h.mustRun("hook", "uninstall", "--repo", root)
	if !strings.Contains(out, "no longer opted in") || len(h.repos().Repos) != 0 {
		t.Fatalf("%s %+v", out, h.repos())
	}
	if code := h.nomiso("hook", "uninstall", "--repo", root); code != 1 {
		t.Fatalf("a path that is neither a repo nor opted in: exit %d", code)
	}
}

// --review opts the repo in for drafts. Installing again without a flag
// (to add a tool, or as doctor suggests) keeps drafts; only --share goes
// back to sharing at once, and says so.
func TestHookInstallReview(t *testing.T) {
	h := newHookEnv(t)
	out := h.mustRun("hook", "install", "--repo", h.repo, "--review", "--tool", "claude-code")
	if !strings.Contains(out, "drafts that only you see") || !h.repos().Repos[0].Review {
		t.Fatalf("review install: %s %+v", out, h.repos())
	}
	out = h.mustRun("hook", "install", "--repo", h.repo, "--tool", "codex")
	if !strings.Contains(out, "drafts that only you see") || strings.Contains(out, "Changed from") || !h.repos().Repos[0].Review {
		t.Fatalf("install without a flag left drafts mode: %s %+v", out, h.repos())
	}
	out = h.mustRun("hook", "install", "--repo", h.repo, "--share")
	if !strings.Contains(out, "shared with the team at once") || !strings.Contains(out, "Changed from drafts to shared at once") ||
		h.repos().Repos[0].Review {
		t.Fatalf("--share: %s %+v", out, h.repos())
	}
	out = h.mustRun("hook", "install", "--repo", h.repo, "--review")
	if !strings.Contains(out, "Changed from shared at once to drafts") || !h.repos().Repos[0].Review {
		t.Fatalf("--review again: %s %+v", out, h.repos())
	}
	if code := h.nomiso("hook", "install", "--repo", h.repo, "--review", "--share"); code != 1 {
		t.Fatalf("--review --share: exit %d", code)
	}
	// A new repo with no flag shares at once (PRD 10.1, standing consent).
	h.mustRun("hook", "uninstall", "--repo", h.repo)
	h.mustRun("hook", "install", "--repo", h.repo)
	if h.repos().Repos[0].Review {
		t.Fatal("a new opt-in without --review is in drafts mode")
	}
}

// A new binary re-points the link and leaves the hook files alone, so Codex
// keeps its trust in them.
func TestHookInstallRepointsShim(t *testing.T) {
	h := newHookEnv(t)
	h.mustRun("hook", "install", "--repo", h.repo)
	codexFile := filepath.Join(h.repo, ".codex", "hooks.json")
	before := readFile(t, codexFile)
	h.exe = h.fakeBinary("elsewhere/nomiso")
	h.mustRun("hook", "install", "--repo", h.repo)
	if target, _ := os.Readlink(h.paths.shimPath()); target != h.exe {
		t.Fatalf("shim -> %q, want %q", target, h.exe)
	}
	if readFile(t, codexFile) != before {
		t.Fatal("re-pointing the link changed the hooks file")
	}
	// Run through the link itself, install keeps the link as it is.
	h.exe = h.paths.shimPath()
	h.mustRun("hook", "install", "--repo", h.repo)
	if target, _ := os.Readlink(h.paths.shimPath()); target != filepath.Join(h.home, "elsewhere/nomiso") {
		t.Fatalf("shim -> %q after an install through it", target)
	}
}

func TestHookInstallRefuses(t *testing.T) {
	h := newHookEnv(t)
	bad := filepath.Join(h.repo, ".claude", "settings.local.json")
	writeFile(t, bad, `{"hooks": {"Stop": "not an array"}}`)
	if code := h.nomiso("hook", "install", "--repo", h.repo); code != 1 || !strings.Contains(h.stderr.String(), "not an array") {
		t.Fatalf("exit %d, stderr %s", code, h.stderr)
	}
	if readFile(t, bad) != `{"hooks": {"Stop": "not an array"}}` {
		t.Fatal("a file nomiso could not read was changed")
	}
	if code := h.nomiso("hook", "install", "--repo", t.TempDir()); code != 1 || !strings.Contains(h.stderr.String(), "not inside a git repository") {
		t.Fatalf("outside a repo: exit %d, %s", code, h.stderr)
	}
	if code := h.nomiso("hook", "install", "--tool", "cursor"); code != 1 {
		t.Fatalf("bad --tool: exit %d", code)
	}
	if code := h.nomiso("hook", "reinstall"); code != 1 {
		t.Fatalf("bad subcommand: exit %d", code)
	}
}

// git runs git in dir, skipping the test when git does not work here.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		if strings.Contains(string(out), "xcrun") || strings.Contains(string(out), "developer tools") {
			t.Skipf("git does not run here: %s", out)
		}
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// With a real repo and a real linked worktree: install from the worktree
// leaves both checkouts clean in git status, and a capture from the
// worktree lands in the spool.
func TestHookInstallRealGitWorktree(t *testing.T) {
	h := newHookEnv(t)
	main := filepath.Join(h.home, "src", "app")
	if err := os.MkdirAll(main, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, main, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(main, "README"), "x\n")
	git(t, main, "add", "README")
	git(t, main, "commit", "-q", "-m", "first")
	wt := filepath.Join(h.home, "src", "app-wt")
	git(t, main, "worktree", "add", "-q", "-b", "feature", wt)

	out := h.mustRun("hook", "install", "--repo", wt)
	if strings.Contains(out, "could not ask git") {
		t.Errorf("git was available but not asked: %s", out)
	}
	if st := git(t, main, "status", "--porcelain"); st != "" {
		t.Errorf("main checkout not clean after install:\n%s", st)
	}
	if st := git(t, wt, "status", "--porcelain"); st != "" {
		t.Errorf("worktree not clean after install:\n%s", st)
	}
	if _, err := os.Stat(filepath.Join(main, ".codex", "hooks.json")); err != nil {
		t.Fatal(err)
	}
	tr := h.transcript("w.jsonl", ccUser("hi from the worktree"))
	h.run(claudeStop(sess, tr, wt, "hello"), "capture", "--source", "claude-code")
	if n := len(h.spoolFiles(".chunk")); n != 1 {
		t.Fatalf("%d chunks from the worktree", n)
	}
	h.mustRun("hook", "uninstall", "--repo", main)
	if st := git(t, main, "status", "--porcelain"); st != "" {
		t.Errorf("main checkout not clean after uninstall:\n%s", st)
	}
}

// A hooks file the repo commits gets a loud warning: the entries name this
// person's paths.
func TestHookInstallWarnsWhenTracked(t *testing.T) {
	h := newHookEnv(t)
	repo := filepath.Join(h.home, "src", "team")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(repo, ".codex", "hooks.json"), fixture(t, "codex_hooks.json"))
	git(t, repo, "add", ".codex/hooks.json")
	git(t, repo, "commit", "-q", "-m", "team hooks")
	out := h.mustRun("hook", "install", "--repo", repo, "--tool", "codex")
	if !strings.Contains(out, "Warning: git tracks .codex/hooks.json") {
		t.Fatalf("no warning:\n%s", out)
	}
}
