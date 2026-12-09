package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// `nomiso hook install` and `uninstall` (PRD 11.1, M1 PR 10).
//
// Where the hooks go, per tool, for a repo named by its main checkout
// (linked worktrees included):
//
//   - Claude Code: <main checkout>/.claude/settings.local.json. It is the
//     personal, uncommitted settings file ("You, in this one project only"),
//     applied over the shared .claude/settings.json, with hook entries
//     merged across files; "In a worktree, it uses the file at the main
//     checkout's root" (code.claude.com/docs/en/settings and
//     code.claude.com/docs/en/worktrees, checked 10 Dec 2026). The shared
//     .claude/settings.json is not used: committed, it would install the
//     hook, with this person's paths, for everyone who clones the repo.
//   - Codex: <main checkout>/.codex/hooks.json. Codex has no personal
//     project file: its project layer is .codex/ ("trusted project
//     .codex/hooks.json"), and "In a linked Git worktree, a project layer can
//     read hooks from the corresponding directory in the main checkout"
//     (learn.chatgpt.com/docs/hooks, checked 10 Dec 2026; M0 saw a worktree
//     ignore its own .codex/). User-level hooks (~/.codex/hooks.json) wait
//     for PRD 19, question 10.
//
// Neither file is ignored by git when nomiso creates it, so install adds an
// anchored line for each to the repo's own $GIT_COMMON_DIR/info/exclude,
// which git reads for every worktree and never commits (gitignore(5),
// gitrepository-layout(5)), and records it; uninstall takes it out again.
//
// The hooks run nomiso through a link nomiso owns,
// $XDG_STATE_HOME/nomiso/bin/nomiso, pointing at the binary that ran
// install. Codex trusts a hook by a hash of its definition and asks again
// when it changes, so the command must not change when the binary moves (a
// rebuild elsewhere, a Homebrew upgrade): running install again re-points
// the link and leaves every hook file as it was.

const (
	toolClaude = "claude-code"
	toolCodex  = "codex"
)

// hookEvents are the events nomiso captures on, for both tools. Codex
// SessionEnd comes late or never (PRD 11.1), so Stop is what captures there;
// SessionEnd only marks the session ended, so flush need not wait 30 idle
// minutes for it.
var hookEvents = []string{"Stop", "SessionEnd"}

// hookFile is where a tool's project hooks live, relative to the main
// checkout.
func hookFile(tool string) string {
	if tool == toolCodex {
		return filepath.Join(".codex", "hooks.json")
	}
	return filepath.Join(".claude", "settings.local.json")
}

// toolName is how a tool is named to people.
func toolName(tool string) string {
	if tool == toolCodex {
		return "Codex"
	}
	return "Claude Code"
}

// shimPath is the link the hooks and the launchd job run.
func (p localPaths) shimPath() string { return filepath.Join(p.state, "bin", "nomiso") }

// ensureShim points the link at the running binary, replacing it in one
// rename. Run through the link itself, it leaves the link alone.
func ensureShim(env Env, paths localPaths) (shim, target string, warn string, err error) {
	shim = paths.shimPath()
	exe, err := env.Executable()
	if err != nil {
		return "", "", "", fmt.Errorf("finding the nomiso binary: %w", err)
	}
	if !filepath.IsAbs(exe) {
		return "", "", "", fmt.Errorf("the nomiso binary's path %q is not absolute", exe)
	}
	if realPath(exe) == realPath(shim) {
		cur, err := os.Readlink(shim)
		if err != nil {
			return "", "", "", fmt.Errorf("reading %s: %w", shim, err)
		}
		return shim, cur, "", nil
	}
	if strings.Contains(exe, string(filepath.Separator)+"go-build") {
		warn = "nomiso is running from a temporary build (go run); the hooks will break when it is deleted. " +
			"Install it first (go install ./cmd/nomiso), then run this again."
	}
	if cur, err := os.Readlink(shim); err == nil && cur == exe {
		return shim, exe, warn, nil
	}
	if err := os.MkdirAll(filepath.Dir(shim), 0o700); err != nil {
		return "", "", "", err
	}
	tmp := shim + ".tmp"
	_ = os.Remove(tmp)
	if err := os.Symlink(exe, tmp); err != nil {
		return "", "", "", fmt.Errorf("linking %s: %w", shim, err)
	}
	if err := os.Rename(tmp, shim); err != nil {
		os.Remove(tmp)
		return "", "", "", fmt.Errorf("linking %s: %w", shim, err)
	}
	return shim, exe, warn, nil
}

// shellQuote quotes s for sh when it holds anything but safe characters.
func shellQuote(s string) string {
	safe := s != ""
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+:@%,=", r)) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// firstWord is the program a hook command runs: the inverse of shellQuote
// for the commands nomiso writes.
func firstWord(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if !strings.HasPrefix(cmd, "'") {
		w, _, _ := strings.Cut(cmd, " ")
		return w
	}
	var b strings.Builder
	for i := 1; i < len(cmd); i++ {
		if cmd[i] != '\'' {
			b.WriteByte(cmd[i])
			continue
		}
		if strings.HasPrefix(cmd[i:], `'\''`) {
			b.WriteByte('\'')
			i += 3
			continue
		}
		break
	}
	return b.String()
}

func captureCommand(shim, tool string) string {
	return shellQuote(shim) + " capture --source " + tool
}

// gitCommonDir is the repository's common git directory for a checkout
// root: <root>/.git, or what a .git file and its commondir point to.
func gitCommonDir(root string) (string, error) {
	gitPath := filepath.Join(root, ".git")
	fi, err := os.Stat(gitPath)
	if err != nil {
		return "", err
	}
	if fi.IsDir() {
		return gitPath, nil
	}
	raw, err := os.ReadFile(gitPath)
	if err != nil {
		return "", err
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
	if !ok {
		return "", fmt.Errorf("%s: not a gitdir file", gitPath)
	}
	gitdir = strings.TrimSpace(gitdir)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(root, gitdir)
	}
	common, err := os.ReadFile(filepath.Join(gitdir, "commondir"))
	if err != nil {
		return gitdir, nil
	}
	c := strings.TrimSpace(string(common))
	if !filepath.IsAbs(c) {
		c = filepath.Join(gitdir, c)
	}
	return filepath.Clean(c), nil
}

// excludeLine is the info/exclude pattern for a hook file: anchored at the
// root of the working tree.
func excludeLine(tool string) string { return "/" + filepath.ToSlash(hookFile(tool)) }

// addExclude appends line to the exclude file unless it is there already.
func addExclude(path, line string) (added bool, err error) {
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(l) == line {
			return false, nil
		}
	}
	if len(raw) > 0 && !bytes.HasSuffix(raw, []byte("\n")) {
		raw = append(raw, '\n')
	}
	raw = append(raw, line+"\n"...)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	return true, writeFileMode(path, raw, 0o644)
}

// removeExclude removes the first line equal to line.
func removeExclude(path, line string) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	lines := strings.SplitAfter(string(raw), "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) == line {
			return writeFileMode(path, []byte(strings.Join(slices.Delete(lines, i, i+1), "")), 0)
		}
	}
	return nil
}

// writeFileMode writes data through a temporary file and a rename, keeping
// the mode of the file it replaces (or using mode for a new one). A symlink
// is followed, so a settings file kept elsewhere stays a link.
func writeFileMode(path string, data []byte, mode fs.FileMode) error {
	path = realPath(path)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	} else if mode == 0 {
		mode = 0o644
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".nomiso-tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// gitTracked says whether git tracks rel in the checkout at root: a hook
// file git tracks would show nomiso's entries, with this person's paths, as
// a change to commit. Without a working git it cannot tell.
func gitTracked(ctx context.Context, root, rel string) (tracked, known bool) {
	git, err := exec.LookPath("git")
	if err != nil {
		return false, false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, git, "-C", root, "ls-files", "--error-unmatch", "--", filepath.ToSlash(rel))
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	err = cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return true, true
	case errors.As(err, &ee) && ee.ExitCode() == 1:
		return false, true
	}
	return false, false
}

type hookOptions struct {
	repo  string
	tools []string
	// review is --review (true) or --share (false); nil keeps an opted-in
	// repo's mode, so a repo in drafts mode never starts sharing because
	// install ran again (to add a tool, or as doctor suggests).
	review *bool
}

func parseHookArgs(args []string, install bool) (hookOptions, error) {
	usage := "usage: nomiso hook install [--repo PATH] [--tool claude-code|codex|both] [--review | --share]"
	if !install {
		usage = "usage: nomiso hook uninstall [--repo PATH]"
	}
	o := hookOptions{tools: []string{toolClaude, toolCodex}}
	for i := 0; i < len(args); i++ {
		name, val, hasVal := strings.Cut(args[i], "=")
		takeVal := func() (string, error) {
			if hasVal {
				return val, nil
			}
			if i+1 >= len(args) {
				return "", errors.New(usage)
			}
			i++
			return args[i], nil
		}
		var err error
		switch {
		case name == "--repo":
			o.repo, err = takeVal()
		case name == "--tool" && install:
			var v string
			if v, err = takeVal(); err == nil {
				switch v {
				case toolClaude, toolCodex:
					o.tools = []string{v}
				case "both":
				default:
					err = errors.New("--tool takes claude-code, codex or both")
				}
			}
		case (name == "--review" || name == "--share") && install && !hasVal:
			v := name == "--review"
			if o.review != nil && *o.review != v {
				err = errors.New("--review and --share do not go together")
			}
			o.review = &v
		default:
			err = errors.New(usage)
		}
		if err != nil {
			return o, err
		}
	}
	return o, nil
}

// resolveRepo returns the main checkout of the repo at dir (the current
// directory when empty).
func resolveRepo(dir string) (string, error) {
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		dir = wd
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(abs); err != nil {
		return "", fmt.Errorf("--repo %s: %w", dir, err)
	}
	root, err := repoRoot(abs)
	if err != nil {
		return "", fmt.Errorf("%s is %w", abs, err)
	}
	if fi, err := os.Stat(filepath.Join(root, ".git")); err != nil || !fi.IsDir() {
		// A submodule or --separate-git-dir checkout: its own root, but the
		// tools' notion of a main checkout may differ. A bare repository has
		// no checkout to put hook files in.
		if _, err := gitCommonDir(root); err != nil {
			return "", fmt.Errorf("%s has no main checkout to install hooks in", root)
		}
	}
	return realPath(root), nil
}

// runHook is `nomiso hook install|uninstall`.
func runHook(ctx context.Context, env Env, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: nomiso hook install|uninstall [--repo PATH]")
	}
	switch args[0] {
	case "install":
		o, err := parseHookArgs(args[1:], true)
		if err != nil {
			return err
		}
		return hookInstall(ctx, env, o)
	case "uninstall":
		o, err := parseHookArgs(args[1:], false)
		if err != nil {
			return err
		}
		return hookUninstall(env, o)
	}
	return fmt.Errorf("nomiso hook: unknown subcommand %q; want install or uninstall", args[0])
}

func hookInstall(ctx context.Context, env Env, o hookOptions) error {
	root, err := resolveRepo(o.repo)
	if err != nil {
		return err
	}
	if home, err := homeDir(env.Getenv); err == nil && realPath(home) == root {
		return fmt.Errorf("%s is your home directory; install into the repo you work in", root)
	}
	paths, err := pathsFor(env.Getenv)
	if err != nil {
		return err
	}
	repos, err := loadOptIn(paths)
	if err != nil {
		return err
	}
	common, err := gitCommonDir(root)
	if err != nil {
		return fmt.Errorf("finding the git directory of %s: %w", root, err)
	}
	shim, target, warn, err := ensureShim(env, paths)
	if err != nil {
		return err
	}
	out := env.Stdout
	if warn != "" {
		fmt.Fprintln(out, "Warning:", warn)
	}

	idx := slices.IndexFunc(repos.Repos, func(r optInRepo) bool { return r.Root != "" && realPath(r.Root) == root })
	var entry optInRepo
	if idx >= 0 {
		entry = repos.Repos[idx]
	} else {
		entry = optInRepo{Root: root, Added: env.Now().UTC().Truncate(time.Second)}
	}
	wasReview, existed := entry.Review, idx >= 0
	if o.review != nil {
		entry.Review = *o.review
	}

	var notes []string
	for _, tool := range o.tools {
		rec, note, err := installTool(ctx, tool, root, common, shim, entry.Hooks)
		if err != nil {
			return fmt.Errorf("%s: %w", toolName(tool), err)
		}
		if note != "" {
			notes = append(notes, note)
		}
		i := slices.IndexFunc(entry.Hooks, func(h hookRecord) bool { return h.Tool == tool })
		if i >= 0 {
			entry.Hooks[i] = rec
		} else {
			entry.Hooks = append(entry.Hooks, rec)
		}
	}
	if idx >= 0 {
		repos.Repos[idx] = entry
	} else {
		repos.Repos = append(repos.Repos, entry)
	}
	if err := saveOptIn(paths, repos); err != nil {
		return err
	}

	if entry.Review {
		fmt.Fprintf(out, "Opted in %s: what the hooks capture becomes drafts that only you see, until you share them\n"+
			"on your page (--share switches to sharing at once).\n", root)
	} else {
		fmt.Fprintf(out, "Opted in %s: what the hooks capture is shared with the team at once (--review switches to drafts).\n", root)
	}
	if existed && wasReview != entry.Review {
		from, to := "drafts", "shared at once"
		if entry.Review {
			from, to = to, from
		}
		fmt.Fprintf(out, "Changed from %s to %s; captures still waiting in the queue are summarised as %s too.\n", from, to, to)
	}
	for _, n := range notes {
		fmt.Fprintln(out, n)
	}
	fmt.Fprintf(out, "The hooks run %s, a link to %s.\n", shim, target)
	for _, tool := range o.tools {
		fmt.Fprintln(out)
		if tool == toolCodex {
			fmt.Fprint(out, codexSteps(root, shim))
		} else {
			fmt.Fprint(out, claudeNote(root))
		}
	}
	fmt.Fprintf(out, "\nThen: nomiso schedule install (runs nomiso flush every 15 minutes), and nomiso doctor to check.\n")
	return nil
}

// installTool merges the tool's two entries into its hook file and keeps
// the file out of git. prev is the repo's earlier records.
func installTool(ctx context.Context, tool, root, common, shim string, prev []hookRecord) (hookRecord, string, error) {
	rel := hookFile(tool)
	file := filepath.Join(root, rel)
	cmd := captureCommand(shim, tool)
	rec := hookRecord{Tool: tool, File: file, Events: hookEvents, Command: cmd}
	var old hookRecord
	if i := slices.IndexFunc(prev, func(h hookRecord) bool { return h.Tool == tool }); i >= 0 {
		old = prev[i]
		rec.CreatedFile, rec.CreatedDir = old.CreatedFile, old.CreatedDir
		rec.ExcludeFile, rec.ExcludeLine = old.ExcludeFile, old.ExcludeLine
	}

	dir := filepath.Dir(file)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		if err := os.Mkdir(dir, 0o755); err != nil {
			return rec, "", err
		}
		rec.CreatedDir = true
	}
	orig, err := os.ReadFile(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		rec.CreatedFile = true
	case err != nil:
		return rec, "", err
	}
	// An earlier install with another command (a different state
	// directory): its entries go before the new ones are added.
	if old.Command != "" && old.Command != cmd {
		if orig, _, _, err = removeHooks(orig, old.Events, []string{old.Command}); err != nil {
			return rec, "", fmt.Errorf("%s: %w", file, err)
		}
	}
	merged, changed, err := addHooks(orig, hookEvents, cmd)
	if err != nil {
		return rec, "", fmt.Errorf("%s: %w", file, err)
	}
	if changed || old.Command != "" && old.Command != cmd {
		if err := writeFileMode(file, merged, 0o644); err != nil {
			return rec, "", err
		}
	}
	note := fmt.Sprintf("%s: added hooks for Stop and SessionEnd to %s.", toolName(tool), file)
	if !changed {
		note = fmt.Sprintf("%s: the hooks for Stop and SessionEnd are already in %s.", toolName(tool), file)
	}

	exclude := filepath.Join(common, "info", "exclude")
	line := excludeLine(tool)
	added, err := addExclude(exclude, line)
	if err != nil {
		return rec, "", fmt.Errorf("keeping %s out of git: %w", rel, err)
	}
	if added {
		rec.ExcludeFile, rec.ExcludeLine = exclude, line
	}
	if tracked, known := gitTracked(ctx, root, rel); tracked {
		note += fmt.Sprintf("\n  Warning: git tracks %s, so the nomiso entries show as a change there. Do not commit them:"+
			" they name paths on this computer and would reach everyone who clones the repo.", rel)
	} else if !known {
		note += fmt.Sprintf("\n  (nomiso could not ask git whether it tracks %s.)", rel)
	}
	return rec, note, nil
}

func claudeNote(root string) string {
	return fmt.Sprintf(`Claude Code:
  Claude Code (2.1.211 or later) reads %s
  in this checkout and in each of its git worktrees. An interactive session runs
  hooks only after you accept the workspace trust dialog: start claude once in
  %s, and once in each worktree that is not inside it, and accept.
  In a session, /hooks lists the two nomiso hooks (Stop and SessionEnd).
`, filepath.Join(root, hookFile(toolClaude)), root)
}

func codexSteps(root, shim string) string {
	return fmt.Sprintf(`Codex runs a project hook only in a trusted project and only after you trust
that hook. In Codex:
  1. cd %s && codex   (a worktree of this repo works too)
  2. If Codex asks whether to trust this folder, trust it. (codex exec: run it
     once with --trust.)
  3. Type /hooks and trust both nomiso hooks, Stop and SessionEnd. Each runs:
       %s
  4. Start a new Codex session, then run nomiso doctor.
Codex skips a hook until you trust it, and asks again if the hook changes.
`, shellQuote(root), captureCommand(shim, toolCodex))
}

// saveOptIn writes repos.json only when it changes.
func saveOptIn(paths localPaths, o optIn) error {
	data := encodeIndented(o)
	if cur, err := os.ReadFile(paths.reposFile()); err == nil && bytes.Equal(cur, data) {
		return nil
	}
	return writeFileAtomic(paths.reposFile(), data)
}

func encodeIndented(v any) []byte {
	var b bytes.Buffer
	_ = json.Indent(&b, encodeJSON(v), "", "  ")
	b.WriteByte('\n')
	return b.Bytes()
}

func hookUninstall(env Env, o hookOptions) error {
	paths, err := pathsFor(env.Getenv)
	if err != nil {
		return err
	}
	repos, err := loadOptIn(paths)
	if err != nil {
		return err
	}
	root, err := resolveRepo(o.repo)
	if err != nil {
		// A checkout that is gone can still be taken off the list by the
		// path it was opted in under.
		abs, aerr := filepath.Abs(o.repo)
		if o.repo == "" || aerr != nil || !slices.ContainsFunc(repos.Repos, func(r optInRepo) bool { return r.Root == abs }) {
			return err
		}
		root = abs
	}
	idx := slices.IndexFunc(repos.Repos, func(r optInRepo) bool { return r.Root != "" && (r.Root == root || realPath(r.Root) == root) })
	var entry optInRepo
	if idx >= 0 {
		entry = repos.Repos[idx]
	}
	out := env.Stdout
	removedAny := false
	for _, tool := range []string{toolClaude, toolCodex} {
		rec := hookRecord{Tool: tool, File: filepath.Join(root, hookFile(tool)), Events: hookEvents}
		if i := slices.IndexFunc(entry.Hooks, func(h hookRecord) bool { return h.Tool == tool }); i >= 0 {
			rec = entry.Hooks[i]
		}
		// The recorded command, and the one install would write now: both
		// run nomiso's own link, so neither is anyone else's hook.
		cmds := []string{captureCommand(paths.shimPath(), tool)}
		if rec.Command != "" && rec.Command != cmds[0] {
			cmds = append(cmds, rec.Command)
		}
		removed, err := uninstallTool(rec, cmds)
		if err != nil {
			return fmt.Errorf("%s: %w", toolName(tool), err)
		}
		if removed {
			removedAny = true
			fmt.Fprintf(out, "%s: removed the nomiso hooks from %s.\n", toolName(tool), rec.File)
		}
	}
	if idx >= 0 {
		repos.Repos = slices.Delete(repos.Repos, idx, idx+1)
		if err := saveOptIn(paths, repos); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s is no longer opted in: capture stops there, and what the spool still holds\n"+
			"from it is deleted, unsent, at the next nomiso flush.\n", root)
	} else if !removedAny {
		fmt.Fprintf(out, "%s was not opted in and has no nomiso hooks; nothing to remove.\n", root)
		return nil
	}
	if slices.ContainsFunc(entry.Hooks, func(h hookRecord) bool { return h.Tool == toolCodex }) {
		fmt.Fprintln(out, "Codex keeps its trust entries for the removed hooks in ~/.codex/config.toml; they do nothing now.\n"+
			"If other hooks came after nomiso's in .codex/hooks.json, Codex may ask you to trust them again in /hooks.")
	}
	return nil
}

// uninstallTool removes cmds from the record's file, then the file, the
// directory and the exclude line if install created them.
func uninstallTool(rec hookRecord, cmds []string) (removed bool, err error) {
	orig, err := os.ReadFile(rec.File)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err == nil {
		events := rec.Events
		if len(events) == 0 {
			events = hookEvents
		}
		out, changed, empty, err := removeHooks(orig, events, cmds)
		if err != nil {
			return false, fmt.Errorf("%s: %w", rec.File, err)
		}
		removed = changed
		switch {
		case empty && rec.CreatedFile:
			if err := os.Remove(rec.File); err != nil {
				return removed, err
			}
		case changed:
			if err := writeFileMode(rec.File, out, 0); err != nil {
				return removed, err
			}
		}
	}
	if rec.CreatedDir {
		_ = os.Remove(filepath.Dir(rec.File)) // only if empty
	}
	if rec.ExcludeFile != "" && rec.ExcludeLine != "" {
		if err := removeExclude(rec.ExcludeFile, rec.ExcludeLine); err != nil {
			return removed, fmt.Errorf("%s: %w", rec.ExcludeFile, err)
		}
	}
	return removed, nil
}
