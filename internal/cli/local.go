package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Local files of hook capture (PRD 11). Directories are 0700 and files
// 0600: the spool holds transcript text that has not been redacted yet.
//
//	$XDG_STATE_HOME/nomiso/ (default ~/.local/state/nomiso)
//	  checkpoints/<source>_<session>.json   byte offset captured so far
//	  spool/<source>_<session>_g<gen>_<start>-<end>.chunk   new transcript lines
//	  spool/<source>_<session>_fb-<hash>.chunk   last_assistant_message, transcript missing
//	  spool/<same name>.batch                summarised entries waiting for upload
//	  spool/<source>_<session>.retry         summariser backoff
//	  spool/parked/                          what nomiso doctor shows
//	  context/<source>_<session>.txt         last 30 processed lines, redacted
//	  locks/                                 one flock per session, one for flush
//	  paused                                 nomiso pause
//	  nomiso.log                             counts and errors, never text
//	  bin/nomiso                             link to the binary the hooks and the schedule run
//	  launchd.log                            output of the scheduled nomiso flush (macOS)
//	  schedule.log                           output of the scheduled nomiso flush (Linux)
//	$XDG_CONFIG_HOME/nomiso/ (default ~/.config/nomiso)
//	  repos.json                             repos opted in to capture
//	  config.json                            summarizer_cmd and its timeout
type localPaths struct {
	state, config string
}

func (p localPaths) checkpoints() string { return filepath.Join(p.state, "checkpoints") }
func (p localPaths) spool() string       { return filepath.Join(p.state, "spool") }
func (p localPaths) parked() string      { return filepath.Join(p.state, "spool", "parked") }
func (p localPaths) context() string     { return filepath.Join(p.state, "context") }
func (p localPaths) locks() string       { return filepath.Join(p.state, "locks") }
func (p localPaths) pausedFile() string  { return filepath.Join(p.state, "paused") }
func (p localPaths) logFile() string     { return filepath.Join(p.state, "nomiso.log") }
func (p localPaths) reposFile() string   { return filepath.Join(p.config, "repos.json") }
func (p localPaths) configFile() string  { return filepath.Join(p.config, "config.json") }

func pathsFor(getenv func(string) string) (localPaths, error) {
	home := ""
	if getenv("XDG_STATE_HOME") == "" || getenv("XDG_CONFIG_HOME") == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return localPaths{}, fmt.Errorf("local files: %w", err)
		}
		home = h
	}
	return localPaths{state: stateDir(getenv, home), config: filepath.Dir(credentialsFile(getenv, home))}, nil
}

// writeFileAtomic writes data to path through a temporary file in the same
// directory and a rename, so a reader never sees half a file.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(0o600)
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

func readJSON(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(raw, '\n'))
}

// localLog appends one line per event to nomiso.log. Callers pass counts,
// offsets, session ids and error classes only: never transcript text,
// summaries, entry text or tokens. Writing it never fails a command.
type localLog struct {
	path string
	now  func() time.Time
}

const maxLogBytes = 1 << 20

func (l *localLog) Printf(format string, args ...any) {
	if l == nil || l.path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(l.path), 0o700)
	if fi, err := os.Stat(l.path); err == nil && fi.Size() > maxLogBytes {
		_ = os.Rename(l.path, l.path+".1")
	}
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	line := fmt.Sprintf(format, args...)
	line = strings.ReplaceAll(line, "\n", " ")
	fmt.Fprintf(f, "%s %s\n", l.now().UTC().Format(time.RFC3339), line)
}

// optIn is repos.json: the repos where the person gave standing consent to
// hook capture (PRD 10.1, route C). It lives in the person's own config,
// not in the repo: a marker committed to the repo would opt in everyone who
// clones it, and a hook in a shared .claude/settings.json runs for them too.
// `nomiso hook install` adds the repo it installs into, and `nomiso hook
// uninstall` removes it. A repo is named by the top directory
// of its main checkout, so its linked worktrees are included.
type optIn struct {
	Repos []optInRepo `json:"repos"`
	// missing: there is no repos.json. Capture then does nothing, and flush
	// keeps what is spooled rather than read that as every repo opted out
	// (a launchd job with another XDG_CONFIG_HOME, say).
	missing bool
}

type optInRepo struct {
	Root string `json:"root"` // absolute path of the main checkout
	// Review makes the repo's entries drafts (nomiso hook install --review).
	Review bool      `json:"review,omitempty"`
	Added  time.Time `json:"added,omitzero"`
	// Hooks is what `nomiso hook install` added, one record per tool, so
	// `nomiso hook uninstall` removes exactly that (PRD 11.1).
	Hooks []hookRecord `json:"hooks,omitempty"`
}

// hookRecord is one tool's hook entries in one settings file.
type hookRecord struct {
	Tool    string   `json:"tool"`    // claude-code or codex
	File    string   `json:"file"`    // absolute path of the file the entries are in
	Events  []string `json:"events"`  // Stop, SessionEnd
	Command string   `json:"command"` // the command of each entry
	// What install created, which uninstall deletes again once empty.
	CreatedFile bool `json:"created_file,omitempty"`
	CreatedDir  bool `json:"created_dir,omitempty"`
	// ExcludeFile and ExcludeLine: the line install added to the repo's
	// info/exclude to keep File out of git.
	ExcludeFile string `json:"exclude_file,omitempty"`
	ExcludeLine string `json:"exclude_line,omitempty"`
}

// homeDir is $HOME from env, then the OS's answer. Everything under the home
// directory that nomiso writes or reads outside its own XDG directories
// (~/Library/LaunchAgents, ~/.config/systemd/user, ~/.codex) goes through
// it, so tests can point it at a temporary directory.
func homeDir(getenv func(string) string) (string, error) {
	if h := getenv("HOME"); h != "" {
		return h, nil
	}
	return os.UserHomeDir()
}

func loadOptIn(p localPaths) (optIn, error) {
	var o optIn
	err := readJSON(p.reposFile(), &o)
	if errors.Is(err, fs.ErrNotExist) {
		return optIn{missing: true}, nil
	}
	return o, err
}

// find returns the opted-in repo whose root is root, comparing real paths.
func (o optIn) find(root string) (optInRepo, bool) {
	if root == "" {
		return optInRepo{}, false
	}
	want := realPath(root)
	for _, r := range o.Repos {
		if r.Root != "" && filepath.IsAbs(r.Root) && realPath(r.Root) == want {
			return r, true
		}
	}
	return optInRepo{}, false
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// errNoRepo means a directory is not inside a git checkout.
var errNoRepo = errors.New("not inside a git repository")

// repoRoot returns the top directory of the main checkout that dir belongs
// to, reading .git itself (no git subprocess, which would cost the hook's
// time budget). A .git directory marks a checkout. A .git file points into
// another git directory: for a linked worktree that one has a commondir
// file leading to the main repository's .git, whose parent is the main
// checkout (git-worktree(1), gitrepository-layout(5)); a submodule or a
// --separate-git-dir checkout has none and is its own root.
func repoRoot(dir string) (string, error) {
	dir = realPath(dir)
	for {
		gitPath := filepath.Join(dir, ".git")
		fi, err := os.Lstat(gitPath)
		switch {
		case err == nil && fi.IsDir():
			return dir, nil
		case err == nil && fi.Mode().IsRegular():
			return linkedRoot(dir, gitPath)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errNoRepo
		}
		dir = parent
	}
}

func linkedRoot(dir, gitFile string) (string, error) {
	raw, err := os.ReadFile(gitFile)
	if err != nil {
		return "", err
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
	if !ok {
		return "", fmt.Errorf("%s: not a gitdir file", gitFile)
	}
	gitdir = strings.TrimSpace(gitdir)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(dir, gitdir)
	}
	common, err := os.ReadFile(filepath.Join(gitdir, "commondir"))
	if err != nil {
		return dir, nil // a submodule or a separate git dir: its own root
	}
	c := strings.TrimSpace(string(common))
	if !filepath.IsAbs(c) {
		c = filepath.Join(gitdir, c)
	}
	c = realPath(c)
	if filepath.Base(c) == ".git" {
		return filepath.Dir(c), nil
	}
	return c, nil // a bare repository with worktrees
}

// localConfig is config.json.
type localConfig struct {
	// SummarizerCmd is the summariser's argv, run without a shell. An
	// element "{prompt}" is replaced by the Appendix B prompt; without one
	// the prompt goes on stdin ahead of the transcript segment.
	SummarizerCmd []string `json:"summarizer_cmd,omitempty"`
	// SummarizerTimeoutSeconds bounds one summariser run.
	SummarizerTimeoutSeconds int `json:"summarizer_timeout_seconds,omitempty"`
}

// defaultSummarizerCmd is `claude -p` (PRD 11.4) on the person's own
// subscription, with the prompt as its argument and the segment on stdin
// (`cat file | claude -p "query"`), plus three flags from the CLI reference
// (code.claude.com/docs/en/cli-reference, checked 10 Dec 2026):
// --no-session-persistence keeps the summariser's run out of
// ~/.claude/projects, --strict-mcp-config connects no MCP server (not even
// Nōmiso's own connector), and --tools "" turns off every built-in tool, so
// text in a transcript cannot make the summariser read or run anything.
// Not --bare: it skips hooks, but "doesn't use your subscription login"
// (code.claude.com/docs/en/headless, checked 10 Dec 2026).
var defaultSummarizerCmd = []string{"claude", "-p", promptArg, "--no-session-persistence", "--strict-mcp-config", "--tools", ""}

const (
	promptArg                = "{prompt}"
	defaultSummarizerTimeout = 5 * time.Minute
)

func loadConfig(p localPaths) (localConfig, error) {
	var c localConfig
	err := readJSON(p.configFile(), &c)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return localConfig{}, err
	}
	if len(c.SummarizerCmd) == 0 {
		c.SummarizerCmd = defaultSummarizerCmd
	}
	if c.SummarizerCmd[0] == "" {
		return localConfig{}, fmt.Errorf("%s: summarizer_cmd needs a command", p.configFile())
	}
	return c, nil
}

func (c localConfig) timeout() time.Duration {
	if c.SummarizerTimeoutSeconds > 0 {
		return time.Duration(c.SummarizerTimeoutSeconds) * time.Second
	}
	return defaultSummarizerTimeout
}
