package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// `nomiso doctor` (PRD 11.1 and 11.3, M1 PR 10): what stops capture from
// working on this computer, in plain words, each with its fix. It changes
// nothing, except that --clean-parked deletes the parked segments.
//
// Codex trust is read from ~/.codex/config.toml (or $CODEX_HOME), read only:
// a project is trusted by `[projects."<path>"] trust_level = "trusted"`,
// keyed by the main checkout for a linked worktree, and a hook by a
// `[hooks.state."<hooks.json path>:<event>:<group>:<handler>"]` table with
// a trusted_hash. Neither is documented on learn.chatgpt.com/docs/hooks
// (which says only that trust is recorded against the hook's hash); both
// were read in the Codex source (github.com/openai/codex,
// codex-rs/hooks/src/lib.rs hook_key, codex-rs/hooks/src/engine/discovery.rs
// and codex-rs/config/src/loader/mod.rs, 10 Dec 2026) and in a config file
// Codex 0.171.0 wrote. The hash is of Codex's own TOML rendering of the
// hook, so doctor reports that a trust entry exists, never that it still
// matches; Codex's /hooks is the last word.

type finding struct {
	level string // "ok", "note", "warn" or "FAIL"; only warn and FAIL count
	msg   string
	fix   string
}

type doctor struct {
	env      Env
	paths    localPaths
	findings []finding
}

func (d *doctor) add(level, fix, format string, args ...any) {
	d.findings = append(d.findings, finding{level: level, msg: fmt.Sprintf(format, args...), fix: fix})
}

func runDoctor(ctx context.Context, env Env, args []string) int {
	clean := false
	for _, a := range args {
		if a != "--clean-parked" {
			fmt.Fprintln(env.Stderr, "usage: nomiso doctor [--clean-parked]")
			return 2
		}
		clean = true
	}
	paths, err := pathsFor(env.Getenv)
	if err != nil {
		return fail(env.Stderr, err)
	}
	d := &doctor{env: env, paths: paths}
	if clean {
		// The same deletion flush does after 30 days, for every parked file now.
		repos, err := loadOptIn(paths)
		if err != nil {
			return fail(env.Stderr, err)
		}
		n := pruneParked(paths, repos, env.Now(), true)
		fmt.Fprintf(env.Stdout, "Deleted %d parked %s from %s.\n\n", n, plural(n, "file", "files"), paths.parked())
	}
	d.checkSignIn(ctx)
	d.checkPaused()
	d.checkRepos(ctx)
	d.checkSummariser(ctx)
	d.checkSpool()
	d.checkParked()
	d.checkTranscripts()
	d.checkPermissions()
	return d.print()
}

func (d *doctor) print() int {
	out := d.env.Stdout
	fmt.Fprintln(out, "nomiso doctor")
	fmt.Fprintln(out)
	fails, warns := 0, 0
	for _, f := range d.findings {
		switch f.level {
		case "FAIL":
			fails++
		case "warn":
			warns++
		}
		lines := strings.Split(f.msg, "\n")
		fmt.Fprintf(out, "  %-5s %s\n", f.level, lines[0])
		for _, l := range lines[1:] {
			fmt.Fprintf(out, "        %s\n", l)
		}
		if f.fix != "" {
			fmt.Fprintf(out, "        Fix: %s\n", f.fix)
		}
	}
	fmt.Fprintln(out)
	switch {
	case fails > 0:
		fmt.Fprintf(out, "%d %s to fix, %d %s.\n", fails, plural(fails, "problem", "problems"), warns, plural(warns, "warning", "warnings"))
		return 1
	case warns > 0:
		fmt.Fprintf(out, "Capture is set up; %d %s.\n", warns, plural(warns, "warning", "warnings"))
	default:
		fmt.Fprintln(out, "Capture is set up and nothing is waiting on you.")
	}
	return 0
}

const loginFix = "nomiso login --server https://your-nomiso-server"

func (d *doctor) checkSignIn(ctx context.Context) {
	creds := d.env.Creds
	if creds == nil {
		st, err := chooseStore(d.env.Getenv, d.env.GOOS)
		if err != nil {
			d.add("FAIL", "", "Cannot open the credential store: %v", err)
			return
		}
		creds = st
	}
	hc := &http.Client{Timeout: 15 * time.Second}
	if d.env.HTTP != nil {
		c := *d.env.HTTP
		c.Timeout = 15 * time.Second
		hc = &c
	}
	s := &Session{Store: creds, HTTP: hc, Now: d.env.Now}
	c, err := s.Credentials(ctx)
	if errors.Is(err, ErrNotSignedIn) {
		d.add("FAIL", loginFix, "Not signed in on this computer, so nothing can be uploaded.")
		return
	}
	if err != nil {
		d.add("FAIL", loginFix, "Cannot read the stored sign-in: %v", err)
		return
	}
	who, err := describeMe(ctx, s)
	var ue *url.Error
	switch {
	case err == nil:
		d.add("ok", "", "Signed in to %s as %s; the server answers.", c.Server, who)
	case errors.Is(err, ErrLoginRequired):
		d.add("FAIL", loginFix, "The sign-in to %s has expired or was revoked.", c.Server)
	case errors.As(err, &ue):
		d.add("FAIL", "check the network, or whether the server is up; captures wait in the queue meanwhile",
			"Cannot reach %s: %v", c.Server, ue.Err)
	default:
		d.add("FAIL", "", "Checking the sign-in with %s failed: %v", c.Server, err)
	}
}

func (d *doctor) checkPaused() {
	s := loadPause(d.paths)
	switch {
	case s.broken:
		d.add("FAIL", "nomiso resume (it rewrites the file)",
			"%s cannot be read, so capture counts as paused (it fails closed).", d.paths.pausedFile())
	case !s.paused(d.env.Now()):
		d.add("ok", "", "Capture is on.")
	case s.Until.IsZero():
		d.add("warn", "nomiso resume", "Capture is paused until you resume it: nothing written now is ever captured.")
	default:
		d.add("warn", "nomiso resume", "Capture is paused until %s: nothing written until then is ever captured.",
			s.Until.Local().Format("2 Jan 15:04"))
	}
}

func (d *doctor) checkRepos(ctx context.Context) {
	repos, err := loadOptIn(d.paths)
	if err != nil {
		d.add("FAIL", "fix or delete it, then run nomiso hook install --repo PATH", "Cannot read the opted-in repos: %v", err)
		return
	}
	if len(repos.Repos) == 0 {
		d.add("FAIL", "nomiso hook install --repo PATH", "No repo is opted in to capture (%s).", d.paths.reposFile())
		return
	}
	for _, r := range repos.Repos {
		d.checkRepo(ctx, r)
	}
}

func (d *doctor) checkRepo(ctx context.Context, r optInRepo) {
	root := r.Root
	if !filepath.IsAbs(root) {
		d.add("FAIL", "remove it from "+d.paths.reposFile(), "An opted-in repo has no absolute path: %q.", root)
		return
	}
	if _, err := os.Stat(root); err != nil {
		d.add("FAIL", "nomiso hook uninstall --repo "+shellQuote(root)+", or put the checkout back",
			"%s is opted in, but it is gone.", root)
		return
	}
	mode := "shared with the team at once"
	if r.Review {
		mode = "drafts only you see (--review)"
	}
	if rr, err := repoRoot(root); err != nil || rr != realPath(root) {
		d.add("warn", "nomiso hook uninstall, then nomiso hook install in the checkout you use",
			"%s is opted in, but it is no longer the top of a git checkout.", root)
	} else {
		d.add("ok", "", "%s is opted in; its captures are %s.", root, mode)
	}
	if len(r.Hooks) == 0 {
		d.add("warn", "nomiso hook install --repo "+shellQuote(root),
			"%s is opted in, but nomiso has no record of installing its hooks.", root)
		return
	}
	for _, h := range r.Hooks {
		d.checkHooks(ctx, root, h)
	}
}

func (d *doctor) checkHooks(ctx context.Context, root string, h hookRecord) {
	name := toolName(h.Tool)
	reinstall := "nomiso hook install --repo " + shellQuote(root)
	raw, err := os.ReadFile(h.File)
	if err != nil {
		d.add("FAIL", reinstall, "%s: the hook file %s is %s.", name, h.File, errClass(err))
		return
	}
	_, hooks, err := hooksOf(raw)
	if err != nil {
		d.add("FAIL", "fix the file, then "+reinstall, "%s: %s is %v.", name, h.File, err)
		return
	}
	pos := map[string][2]int{}
	var missing []string
	for _, ev := range h.Events {
		g, i, found := hookPosition(hooks, ev, h.Command)
		if !found {
			missing = append(missing, ev)
			continue
		}
		pos[ev] = [2]int{g, i}
	}
	if len(missing) > 0 {
		d.add("FAIL", reinstall, "%s: the nomiso hook for %s is missing from %s.", name, strings.Join(missing, " and "), h.File)
	} else {
		d.add("ok", "", "%s: hooks for %s in %s.", name, strings.Join(h.Events, " and "), h.File)
	}
	bin := firstWord(h.Command)
	if !isExecutable(bin) {
		target, _ := os.Readlink(bin)
		what := bin
		if target != "" {
			what = fmt.Sprintf("%s, a link to %s", bin, target)
		}
		d.add("FAIL", "run "+reinstall+" with the nomiso you use now: it points the link at it",
			"%s: the hooks run %s, which is missing or not executable.", name, what)
	}
	rel, _ := filepath.Rel(root, h.File)
	if tracked, _ := gitTracked(ctx, root, rel); tracked {
		d.add("warn", "keep the nomiso entries out of your commits",
			"%s: git tracks %s, so the nomiso entries show as a change there.", name, rel)
	}
	switch h.Tool {
	case toolClaude:
		for _, p := range []string{root, filepath.Join(root, ".git"), filepath.Join(root, ".claude")} {
			if ownedByOther(p) {
				d.add("warn", "make the repo yours (chown), or ask for user-level hooks",
					"Claude Code: %s belongs to another user, so Claude Code does not read %s from the repo root.", p, hookFile(toolClaude))
				break
			}
		}
		d.add("note", "", "Claude Code: nomiso cannot see whether you accepted the workspace trust dialog\n"+
			"for %s; interactive sessions run no hooks until you do (/hooks lists them).", root)
	case toolCodex:
		if len(missing) == 0 {
			d.checkCodexTrust(root, h, pos)
		}
	}
}

func codexEventKey(event string) string {
	if event == "SessionEnd" {
		return "session_end"
	}
	return strings.ToLower(event)
}

func (d *doctor) checkCodexTrust(root string, h hookRecord, pos map[string][2]int) {
	home, err := homeDir(d.env.Getenv)
	if err != nil {
		d.add("warn", "check /hooks in Codex", "Codex: cannot find the home directory, so nomiso cannot tell whether the hooks are trusted.")
		return
	}
	codexHome := d.env.Getenv("CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	cfgPath := filepath.Join(codexHome, "config.toml")
	steps := fmt.Sprintf("run codex in %s, trust the folder, then type /hooks and trust both nomiso hooks", shellQuote(root))
	raw, err := os.ReadFile(cfgPath)
	if errors.Is(err, fs.ErrNotExist) {
		d.add("FAIL", steps, "Codex: %s is not trusted, and the nomiso hooks are not reviewed (there is no %s yet).", root, cfgPath)
		return
	}
	if err != nil {
		d.add("warn", "check /hooks in Codex", "Codex: cannot read %s (%s), so nomiso cannot tell whether the hooks are trusted.", cfgPath, errClass(err))
		return
	}
	tables := tomlTables(raw)
	if len(tables) == 0 {
		d.add("warn", "check /hooks in Codex", "Codex: cannot read %s, so nomiso cannot tell whether the hooks are trusted.", cfgPath)
		return
	}
	trust := ""
	for _, k := range []string{root, realPath(root)} {
		if t, ok := tables[tomlKey("projects", k)]; ok && t["trust_level"] != "" {
			trust = t["trust_level"]
			break
		}
	}
	switch trust {
	case "trusted":
		d.add("ok", "", "Codex: %s is a trusted project.", root)
	case "":
		d.add("FAIL", steps, "Codex: %s is not a trusted project, so Codex runs none of its hooks.", root)
	default:
		d.add("FAIL", "trust it again in Codex, or edit trust_level in "+cfgPath, "Codex: %s is marked %q.", root, trust)
	}
	for _, ev := range h.Events {
		p := pos[ev]
		var state map[string]string
		for _, f := range []string{h.File, realPath(h.File)} {
			key := fmt.Sprintf("%s:%s:%d:%d", f, codexEventKey(ev), p[0], p[1])
			if s, ok := tables[tomlKey("hooks", "state", key)]; ok {
				state = s
				break
			}
		}
		switch {
		case state == nil || state["trusted_hash"] == "":
			d.add("FAIL", "type /hooks in Codex and trust it", "Codex: the nomiso %s hook is not reviewed yet, so it does not run.", ev)
		case state["enabled"] == "false":
			d.add("FAIL", "type /hooks in Codex and turn it on", "Codex: the nomiso %s hook is turned off in /hooks.", ev)
		default:
			d.add("ok", "", "Codex: the nomiso %s hook was trusted. (Codex asks again if a hook changes;\n"+
				"nomiso cannot check the hash, so /hooks in Codex is the last word.)", ev)
		}
	}
}

func (d *doctor) checkSummariser(ctx context.Context) {
	cfg, err := loadConfig(d.paths)
	if err != nil {
		d.add("FAIL", "fix "+d.paths.configFile(), "The summariser settings cannot be read: %v", err)
		return
	}
	name := cfg.SummarizerCmd[0]
	if p, ok := lookPathIn(name, d.env.Getenv("PATH")); ok {
		d.add("ok", "", "The summariser %s is %s.", name, p)
	} else {
		d.add("FAIL", "install Claude Code, or set summarizer_cmd in "+d.paths.configFile(),
			"The summariser %q is not found on this terminal's PATH.", name)
	}
	if d.env.GOOS == "linux" {
		d.checkSystemd(ctx, name)
		return
	}
	plist, err := plistPath(d.env.Getenv)
	if err != nil {
		d.add("FAIL", "", "Cannot find the launchd job: %v", err)
		return
	}
	program, jobEnv, err := readJob(plist)
	if errors.Is(err, fs.ErrNotExist) {
		d.add("FAIL", "nomiso schedule install", "No launchd job: nothing runs nomiso flush on a schedule, so captures are never uploaded.")
		return
	}
	if err != nil {
		d.add("FAIL", "nomiso schedule install", "The launchd job %s cannot be read: %v", plist, err)
		return
	}
	_, code, err := d.env.Launchctl(ctx, "print", guiDomain()+"/"+scheduleLabel)
	switch {
	case err != nil:
		d.add("warn", "launchctl print "+guiDomain()+"/"+scheduleLabel, "Cannot ask launchd whether the job is loaded: %v", err)
	case code != 0:
		d.add("FAIL", "nomiso schedule install", "The launchd job %s is written but not loaded, so it does not run.", scheduleLabel)
	default:
		d.add("ok", "", "The launchd job %s is loaded (%s).", scheduleLabel, plist)
	}
	d.checkJob("launchd job", name, program, jobEnv)
}

// checkSystemd is checkSummariser's schedule check on Linux: the systemd
// user timer that schedule install writes.
func (d *doctor) checkSystemd(ctx context.Context, name string) {
	dir, err := systemdUserDir(d.env.Getenv)
	if err != nil {
		d.add("FAIL", "", "Cannot find the systemd timer: %v", err)
		return
	}
	service := filepath.Join(dir, systemdService)
	program, jobEnv, err := readUnit(service)
	if errors.Is(err, fs.ErrNotExist) {
		if _, _, err := d.env.Systemctl(ctx, "is-enabled", systemdTimer); err != nil {
			// No systemctl at all: cron is the way, and doctor cannot see cron.
			d.add("warn", "run nomiso flush every 15 minutes from cron; nomiso schedule install prints the crontab line",
				"No systemctl here (%v): nomiso cannot tell whether anything runs nomiso flush on a schedule.", err)
			return
		}
		d.add("FAIL", "nomiso schedule install", "No systemd timer: nothing runs nomiso flush on a schedule, so captures are never uploaded.")
		return
	}
	if err != nil {
		d.add("FAIL", "nomiso schedule install", "The systemd service %s cannot be read: %v", service, err)
		return
	}
	_, enabled, err1 := d.env.Systemctl(ctx, "is-enabled", systemdTimer)
	_, active, err2 := d.env.Systemctl(ctx, "is-active", systemdTimer)
	switch {
	case err1 != nil || err2 != nil:
		d.add("warn", "systemctl --user status "+systemdTimer, "Cannot ask systemd whether the timer is on: %v", errors.Join(err1, err2))
	case enabled != 0 || active != 0:
		d.add("FAIL", "nomiso schedule install", "The systemd timer %s is written but not enabled and active, so it does not run.", systemdTimer)
	default:
		d.add("ok", "", "The systemd timer %s is enabled and active (%s).", systemdTimer, filepath.Join(dir, systemdTimer))
	}
	d.checkJob("systemd service", name, program, jobEnv)
}

// checkJob checks what a scheduled job runs, and that its PATH finds the
// summariser.
func (d *doctor) checkJob(kind, name string, program []string, jobEnv map[string]string) {
	if len(program) == 0 || !isExecutable(program[0]) {
		bin := ""
		if len(program) > 0 {
			bin = program[0]
		}
		d.add("FAIL", "nomiso schedule install", "The %s runs %q, which is missing or not executable.", kind, bin)
	}
	if p, ok := lookPathIn(name, jobEnv["PATH"]); ok {
		d.add("ok", "", "The %s's PATH finds the summariser (%s).", kind, p)
	} else {
		d.add("FAIL", "nomiso schedule install, from a terminal where `command -v "+name+"` finds it",
			"The %s's PATH does not find the summariser %q, so flush cannot summarise.", kind, name)
	}
}

func (d *doctor) checkSpool() {
	des, err := os.ReadDir(d.paths.spool())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		d.add("FAIL", "", "Cannot read the queue %s: %s", d.paths.spool(), errClass(err))
		return
	}
	sessions := map[string]bool{}
	chunks, batches, retrying := 0, 0, 0
	var oldest time.Time
	for _, de := range des {
		name := de.Name()
		isChunk, isBatch := strings.HasSuffix(name, ".chunk"), strings.HasSuffix(name, ".batch")
		if !isChunk && !isBatch {
			continue
		}
		if i := strings.Index(name, "_g"); i > 0 {
			sessions[name[:i]] = true
		} else if i := strings.Index(name, "_fb-"); i > 0 {
			sessions[name[:i]] = true
		}
		if fi, err := de.Info(); err == nil && (oldest.IsZero() || fi.ModTime().Before(oldest)) {
			oldest = fi.ModTime()
		}
		if isChunk {
			chunks++
			continue
		}
		batches++
		var b batch
		if readJSON(filepath.Join(d.paths.spool(), name), &b) == nil && b.Attempts > 0 {
			retrying++
		}
	}
	if chunks+batches == 0 {
		d.add("ok", "", "The queue is empty.")
		return
	}
	age := max(0, d.env.Now().Sub(oldest).Round(time.Minute))
	msg := fmt.Sprintf("The queue holds %d %s (%d new %s, %d summarised and waiting to upload",
		len(sessions), plural(len(sessions), "session", "sessions"), chunks, plural(chunks, "chunk", "chunks"), batches)
	if retrying > 0 {
		msg += fmt.Sprintf(", %d of them retrying", retrying)
	}
	msg += fmt.Sprintf("); the oldest is %s old.", age)
	if age > 24*time.Hour {
		d.add("warn", "run nomiso flush --now and read what it says; "+d.paths.logFile()+" has the details", "%s", msg)
	} else {
		d.add("ok", "", "%s Sessions are summarised after 30 idle minutes.", msg)
	}
}

// parkedNote is the note flush writes next to parked files.
type parkedNote struct {
	Reason string    `json:"reason"`
	Parked time.Time `json:"parked"`
	Files  []string  `json:"files"`
}

func (d *doctor) checkParked() {
	des, err := os.ReadDir(d.paths.parked())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		d.add("FAIL", "", "Cannot read %s: %s", d.paths.parked(), errClass(err))
		return
	}
	var notes []parkedNote
	for _, de := range des {
		if !strings.HasSuffix(de.Name(), ".parked.json") {
			continue
		}
		var n parkedNote
		if readJSON(filepath.Join(d.paths.parked(), de.Name()), &n) != nil {
			n.Reason = "unreadable note " + de.Name()
		}
		notes = append(notes, n)
	}
	if len(notes) == 0 {
		d.add("ok", "", "Nothing is parked.")
		return
	}
	slices.SortFunc(notes, func(a, b parkedNote) int { return a.Parked.Compare(b.Parked) })
	var b strings.Builder
	fmt.Fprintf(&b, "%d %s parked and will not be uploaded; nomiso flush deletes each %d days after it was parked:",
		len(notes), plural(len(notes), "segment is", "segments are"), int(keepParked/(24*time.Hour)))
	for i, n := range notes {
		if i == 5 {
			fmt.Fprintf(&b, "\n  and %d more", len(notes)-5)
			break
		}
		when, gone := "unknown date", ""
		if !n.Parked.IsZero() {
			when = n.Parked.Local().Format("2 Jan 15:04")
			gone = " (deleted after " + n.Parked.Add(keepParked).Local().Format("2 Jan") + ")"
		}
		fmt.Fprintf(&b, "\n  %s: %s%s", when, n.Reason, gone)
	}
	d.add("warn", "look at them in "+d.paths.parked()+"; nomiso doctor --clean-parked deletes them now", "%s", b.String())
}

// checkTranscripts reports the hooks that found no transcript (PRD 11.3:
// "Transcript file missing: skip, log, show in nomiso doctor"), from the
// local log of the last 7 days.
func (d *doctor) checkTranscripts() {
	since := d.env.Now().Add(-7 * 24 * time.Hour)
	n := 0
	var last time.Time
	for _, p := range []string{d.paths.logFile() + ".1", d.paths.logFile()} {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			line := sc.Text()
			if !strings.Contains(line, "transcript unreadable") {
				continue
			}
			ts, _, _ := strings.Cut(line, " ")
			t, err := time.Parse(time.RFC3339, ts)
			if err != nil || t.Before(since) {
				continue
			}
			n++
			if t.After(last) {
				last = t
			}
		}
		f.Close()
	}
	if n == 0 {
		d.add("ok", "", "Every hook in the last 7 days found its transcript.")
		return
	}
	d.add("warn", "none needed if it is rare; "+d.paths.logFile()+" has each case",
		"%d %s in the last 7 days found no transcript (last %s); those sessions were captured from\n"+
			"the final reply only.", n, plural(n, "hook", "hooks"), last.Local().Format("2 Jan 15:04"))
}

// checkPermissions reports local files others can read: the queue holds
// transcript text not yet redacted, and the config the credentials file.
func (d *doctor) checkPermissions() {
	var open []string
	for _, dir := range []string{d.paths.state, d.paths.config} {
		_ = filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
			if err != nil || de.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			if fi, err := de.Info(); err == nil && fi.Mode().Perm()&0o077 != 0 {
				open = append(open, fmt.Sprintf("%s (%04o)", p, fi.Mode().Perm()))
			}
			return nil
		})
	}
	if len(open) == 0 {
		d.add("ok", "", "Local files are private to you (%s, %s).", d.paths.state, d.paths.config)
		return
	}
	shown := open[:min(len(open), 3)]
	more := ""
	if len(open) > 3 {
		more = fmt.Sprintf("\nand %d more", len(open)-3)
	}
	d.add("warn", fmt.Sprintf("chmod -R go-rwx %s %s", shellQuote(d.paths.state), shellQuote(d.paths.config)),
		"Other users of this computer can read:\n%s%s", strings.Join(shown, "\n"), more)
}

// tomlKey names a TOML table by its key segments.
func tomlKey(segs ...string) string { return strings.Join(segs, "\x00") }

// tomlTables reads, from a TOML file, the tables declared with [a."b"]
// headers and their `key = value` lines (dotted keys included), with string
// values unquoted and other values as written. It is enough for the tables
// Codex writes in config.toml; arrays of tables, inline tables and
// multi-line values are skipped.
func tomlTables(raw []byte) map[string]map[string]string {
	tables := map[string]map[string]string{}
	var cur []string
	inTable := true // the root table
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
			continue
		case strings.HasPrefix(line, "[["):
			inTable = false
			continue
		case strings.HasPrefix(line, "["):
			segs, rest, ok := tomlKeyPath(line[1:])
			rest = strings.TrimSpace(rest)
			if !ok || !strings.HasPrefix(rest, "]") {
				inTable = false
				continue
			}
			cur, inTable = segs, true
			if _, ok := tables[tomlKey(cur...)]; !ok {
				tables[tomlKey(cur...)] = map[string]string{}
			}
			continue
		}
		if !inTable {
			continue
		}
		segs, rest, ok := tomlKeyPath(line)
		rest = strings.TrimSpace(rest)
		if !ok || !strings.HasPrefix(rest, "=") {
			continue
		}
		val, ok := tomlValue(strings.TrimSpace(rest[1:]))
		if !ok {
			continue
		}
		table := tomlKey(append(slices.Clone(cur), segs[:len(segs)-1]...)...)
		if tables[table] == nil {
			tables[table] = map[string]string{}
		}
		tables[table][segs[len(segs)-1]] = val
	}
	return tables
}

// tomlKeyPath reads a dotted key from the start of s.
func tomlKeyPath(s string) (segs []string, rest string, ok bool) {
	for {
		s = strings.TrimLeft(s, " \t")
		var seg string
		switch {
		case strings.HasPrefix(s, `"`):
			v, n, ok := tomlBasicString(s)
			if !ok {
				return nil, "", false
			}
			seg, s = v, s[n:]
		case strings.HasPrefix(s, "'"):
			end := strings.IndexByte(s[1:], '\'')
			if end < 0 {
				return nil, "", false
			}
			seg, s = s[1:1+end], s[2+end:]
		default:
			n := 0
			for n < len(s) && (s[n] >= 'a' && s[n] <= 'z' || s[n] >= 'A' && s[n] <= 'Z' || s[n] >= '0' && s[n] <= '9' || s[n] == '_' || s[n] == '-') {
				n++
			}
			if n == 0 {
				return nil, "", false
			}
			seg, s = s[:n], s[n:]
		}
		segs = append(segs, seg)
		s = strings.TrimLeft(s, " \t")
		if !strings.HasPrefix(s, ".") {
			return segs, s, true
		}
		s = s[1:]
	}
}

// tomlBasicString reads a "basic string" at the start of s and returns its
// value and length.
func tomlBasicString(s string) (string, int, bool) {
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch c {
		case '"':
			return b.String(), i + 1, true
		case '\\':
			if i+1 >= len(s) {
				return "", 0, false
			}
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'u', 'U':
				n := 4
				if s[i] == 'U' {
					n = 8
				}
				if i+n >= len(s) {
					return "", 0, false
				}
				r, err := strconv.ParseUint(s[i+1:i+1+n], 16, 32)
				if err != nil {
					return "", 0, false
				}
				b.WriteRune(rune(r))
				i += n
			default:
				b.WriteByte(s[i])
			}
		default:
			b.WriteByte(c)
		}
	}
	return "", 0, false
}

// tomlValue reads a one-line value: a string unquoted, anything else as
// written up to a comment.
func tomlValue(s string) (string, bool) {
	switch {
	case strings.HasPrefix(s, `"""`) || strings.HasPrefix(s, "'''") || strings.HasPrefix(s, "[") || strings.HasPrefix(s, "{"):
		return "", false
	case strings.HasPrefix(s, `"`):
		v, _, ok := tomlBasicString(s)
		return v, ok
	case strings.HasPrefix(s, "'"):
		end := strings.IndexByte(s[1:], '\'')
		if end < 0 {
			return "", false
		}
		return s[1 : 1+end], true
	}
	v, _, _ := strings.Cut(s, "#")
	return strings.TrimSpace(v), true
}
