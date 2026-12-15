// Package cli is the nomiso command line (PRD 11): sign-in (`nomiso login`,
// `logout`, `whoami`; PRD 9, M1 PR 8), hook capture (`nomiso capture`,
// `flush`, `pause`, `resume`; PRD 11, M1 PR 9) and its setup (`nomiso hook`,
// `doctor`, `schedule`; PRD 11.1, M1 PR 10).
//
// It imports only the standard library and the stdlib-only internal/version,
// internal/redact and internal/entrycheck, so the CLI binary does not carry
// the server's SQLite.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/tushardhara/nomiso/internal/version"
)

// EnvServer is the server `nomiso login` uses when --server is not given.
const EnvServer = "NOMISO_SERVER"

// Env is what Run needs from the outside. Nil fields get the real thing.
type Env struct {
	Stdin          io.Reader // nil: os.Stdin
	Stdout, Stderr io.Writer
	HTTP           *http.Client           // nil: 30-second timeout
	Creds          CredStore              // nil: chosen by NOMISO_CREDENTIALS
	OpenBrowser    func(url string) error // nil: open(1) on macOS, xdg-open(1) on Linux
	Getenv         func(string) string    // nil: os.Getenv
	Now            func() time.Time       // nil: time.Now
	LoginTimeout   time.Duration          // zero: DefaultLoginTimeout
	// Executable is the running binary, which the hooks' link points at.
	Executable func() (string, error) // nil: os.Executable
	// Launchctl runs /bin/launchctl with args and returns its combined
	// output and exit code; err is set only when it could not run.
	Launchctl func(ctx context.Context, args ...string) (out []byte, code int, err error) // nil: the real one
	// Systemctl runs `systemctl --user` with args, as Launchctl does; it
	// only ever reaches the person's own service manager.
	Systemctl func(ctx context.Context, args ...string) (out []byte, code int, err error) // nil: the real one
	// GOOS picks the credential store and the scheduler; the CLI runs on
	// darwin and linux only.
	GOOS string // empty: runtime.GOOS
}

const usage = `usage: nomiso <command>

commands:
  login [--server URL]   sign in through the browser; URL defaults to $NOMISO_SERVER,
                         then to the server of the last login
  whoami                 show who is signed in, and where
  logout                 remove the tokens from this computer
  capture                run by a Claude Code or Codex hook: spool the session's new
                         transcript lines (opted-in repos only; never fails the hook)
  flush [--now]          summarise spooled sessions with summarizer_cmd, redacted,
                         and upload the entries; --now skips the 30-minute idle rule
  pause [--for 2h]       stop hook capture on this computer
  resume                 start it again
  hook install [--repo PATH] [--tool claude-code|codex|both] [--review | --share]
                         opt a repo in to capture and add the Claude Code and Codex
                         hooks to its main checkout; --review makes entries drafts,
                         --share shares them at once (the default for a new repo)
  hook uninstall [--repo PATH]
                         remove exactly what hook install added, and the opt-in
  schedule install [--every 15m]
                         run nomiso flush every 15 minutes and at login: a launchd job
                         on macOS, a systemd user timer on Linux
  schedule uninstall     stop and remove that job
  doctor [--clean-parked]
                         check sign-in, hooks, Codex trust, the schedule and the
                         queue; --clean-parked deletes parked segments
  version                print the version

Tokens are kept in the macOS Keychain on macOS, and in
~/.config/nomiso/credentials.json (mode 0600) on Linux. Set NOMISO_CREDENTIALS=file
to use that file on macOS too.

Capture works only in repos listed in ~/.config/nomiso/repos.json, and keeps its
queue in ~/.local/state/nomiso/. The summariser sends redacted transcript text to
its own model provider (claude -p by default); only the entries it writes reach
the Nōmiso server.

nomiso runs on macOS and Linux. Windows is not supported (docs/cli.md).
`

// Run runs one command and returns the exit code: 0 on success, 1 on
// failure, 2 on bad usage.
func Run(ctx context.Context, args []string, env Env) int {
	env = env.withDefaults()
	if len(args) == 0 {
		fmt.Fprint(env.Stderr, usage)
		return 2
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "capture", "version", "--version", "-v", "help", "--help", "-h":
	default:
		if !supportedOS(env.GOOS) {
			fmt.Fprintf(env.Stderr, "nomiso: %s is not supported; the nomiso CLI runs on macOS and Linux (docs/cli.md)\n", env.GOOS)
			return 1
		}
	}
	switch cmd {
	case "capture":
		// Before any flag parsing or credential store: a hook must always get
		// exit 0 and an empty stdout.
		return runCapture(env, rest)
	case "pause":
		if err := runPause(env, rest); err != nil {
			return fail(env.Stderr, err)
		}
		return 0
	case "resume":
		if err := runResume(env); err != nil {
			return fail(env.Stderr, err)
		}
		return 0
	case "flush":
		if err := runFlush(ctx, env, rest); err != nil {
			return fail(env.Stderr, err)
		}
		return 0
	case "hook":
		if err := runHook(ctx, env, rest); err != nil {
			return fail(env.Stderr, err)
		}
		return 0
	case "schedule":
		if err := runSchedule(ctx, env, rest); err != nil {
			return fail(env.Stderr, err)
		}
		return 0
	case "doctor":
		return runDoctor(ctx, env, rest)
	case "version", "--version", "-v":
		fmt.Fprintln(env.Stdout, "nomiso", version.Version)
		return 0
	case "help", "--help", "-h":
		fmt.Fprint(env.Stdout, usage)
		return 0
	case "login", "logout", "whoami":
	default:
		fmt.Fprintf(env.Stderr, "nomiso: unknown command %q\n\n%s", cmd, usage)
		return 2
	}

	fs := flag.NewFlagSet("nomiso "+cmd, flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	fs.Usage = func() { fmt.Fprint(env.Stderr, usage) }
	server := ""
	if cmd == "login" {
		fs.StringVar(&server, "server", "", "server URL, e.g. https://nomiso.example.com")
	}
	if err := fs.Parse(rest); err != nil || fs.NArg() != 0 {
		if err == nil {
			fs.Usage()
		}
		return 2
	}
	if env.Creds == nil {
		st, err := chooseStore(env.Getenv, env.GOOS)
		if err != nil {
			return fail(env.Stderr, err)
		}
		env.Creds = st
	}

	var err error
	switch cmd {
	case "login":
		err = runLogin(ctx, env, server)
	case "whoami":
		err = runWhoami(ctx, env)
	case "logout":
		err = runLogout(ctx, env)
	}
	if err != nil {
		return fail(env.Stderr, err)
	}
	return 0
}

func (e Env) withDefaults() Env {
	if e.Stdin == nil {
		e.Stdin = os.Stdin
	}
	if e.Stdout == nil {
		e.Stdout = os.Stdout
	}
	if e.Stderr == nil {
		e.Stderr = os.Stderr
	}
	if e.HTTP == nil {
		e.HTTP = &http.Client{Timeout: 30 * time.Second}
	}
	if e.OpenBrowser == nil {
		e.OpenBrowser = openBrowser
	}
	if e.Getenv == nil {
		e.Getenv = os.Getenv
	}
	if e.Now == nil {
		e.Now = time.Now
	}
	if e.LoginTimeout <= 0 {
		e.LoginTimeout = DefaultLoginTimeout
	}
	if e.Executable == nil {
		e.Executable = os.Executable
	}
	if e.Launchctl == nil {
		e.Launchctl = runLaunchctl
	}
	if e.Systemctl == nil {
		e.Systemctl = runSystemctl
	}
	if e.GOOS == "" {
		e.GOOS = runtime.GOOS
	}
	return e
}

func fail(stderr io.Writer, err error) int {
	if errors.Is(err, ErrNotSignedIn) {
		fmt.Fprintln(stderr, "nomiso: not signed in; run: nomiso login --server https://your-nomiso-server")
		return 1
	}
	fmt.Fprintln(stderr, "nomiso:", err)
	return 1
}

// supportedOS says whether the CLI runs on goos. Capture, the schedule and
// the credential stores are built for these two only.
func supportedOS(goos string) bool { return goos == "darwin" || goos == "linux" }

// browserCommand opens url: open(1) on macOS, xdg-open(1) from xdg-utils
// on Linux. Nil elsewhere.
func browserCommand(goos, url string) *exec.Cmd {
	switch goos {
	case "darwin":
		return exec.Command("/usr/bin/open", url)
	case "linux":
		return exec.Command("xdg-open", url)
	}
	return nil
}

// openBrowser opens url in the person's browser. Where it cannot, the
// printed URL is the way in.
func openBrowser(url string) error {
	cmd := browserCommand(runtime.GOOS, url)
	if cmd == nil {
		return errors.New("no browser opener on " + runtime.GOOS)
	}
	if runtime.GOOS == "darwin" {
		return cmd.Run() // open(1) returns at once
	}
	// xdg-open may wait for the browser it starts (unverified); login must not.
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func runLogin(ctx context.Context, env Env, server string) error {
	if server == "" {
		server = env.Getenv(EnvServer)
	}
	if server == "" {
		c, err := env.Creds.Load(ctx)
		if err != nil && !errors.Is(err, ErrNotSignedIn) {
			return err
		}
		server = c.Server
	}
	if server == "" {
		return fmt.Errorf("which server? run: nomiso login --server https://your-nomiso-server (or set %s)", EnvServer)
	}
	flow := loginFlow{hc: env.HTTP, open: env.OpenBrowser, now: env.Now, timeout: env.LoginTimeout, stderr: env.Stderr}
	c, err := flow.run(ctx, server)
	if err != nil {
		return err
	}
	unlock, err := env.Creds.Lock()
	if err != nil {
		return err
	}
	err = env.Creds.Save(ctx, c)
	unlock()
	if err != nil {
		return fmt.Errorf("signed in, but saving the tokens failed: %w", err)
	}
	me, err := whoami(ctx, env)
	if err != nil {
		return fmt.Errorf("signed in to %s and saved the tokens, but checking who failed: %w", c.Server, err)
	}
	fmt.Fprintf(env.Stdout, "Signed in to %s as %s.\n", c.Server, me)
	if fs, ok := env.Creds.(*FileStore); ok {
		fmt.Fprintf(env.Stdout, "The tokens are kept in %s (mode 0600).\n", fs.Path)
	}
	return nil
}

func runWhoami(ctx context.Context, env Env) error {
	s := &Session{Store: env.Creds, HTTP: env.HTTP, Now: env.Now}
	c, err := s.Credentials(ctx)
	if err != nil {
		return err
	}
	me, err := describeMe(ctx, s)
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "Signed in to %s as %s.\n", c.Server, me)
	return nil
}

func whoami(ctx context.Context, env Env) (string, error) {
	return describeMe(ctx, &Session{Store: env.Creds, HTTP: env.HTTP, Now: env.Now})
}

// me is GET /api/me.
type me struct {
	Name   string   `json:"name"`
	Email  string   `json:"email"`
	Scopes []string `json:"scopes"`
}

// describeMe asks the server who the token belongs to.
func describeMe(ctx context.Context, s *Session) (string, error) {
	resp, err := s.Do(ctx, http.MethodGet, "/api/me", nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := readAllLimited(resp.Body, maxResponse)
	if err != nil {
		return "", fmt.Errorf("GET /api/me: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return "", fmt.Errorf("%w (the server refused the refreshed token)", ErrLoginRequired)
	default:
		return "", fmt.Errorf("GET /api/me: HTTP %d", resp.StatusCode)
	}
	var m me
	if err := json.Unmarshal(raw, &m); err != nil || m.Name == "" {
		return "", errors.New("GET /api/me: unexpected answer")
	}
	return fmt.Sprintf("%s <%s> (scope: %s)", clean(m.Name), clean(m.Email), clean(strings.Join(m.Scopes, " "))), nil
}

// runLogout deletes the local tokens. nomisod has no revocation endpoint
// (RFC 7009) yet, so the server is not told.
func runLogout(ctx context.Context, env Env) error {
	unlock, err := env.Creds.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	c, err := env.Creds.Load(ctx)
	if errors.Is(err, ErrNotSignedIn) {
		fmt.Fprintln(env.Stdout, "Not signed in; nothing to remove.")
		return nil
	}
	// Unreadable credentials are deleted too: that is what logout is for.
	if err := env.Creds.Delete(ctx); err != nil {
		return err
	}
	where := "the server"
	if c.Server != "" {
		where = c.Server
	}
	fmt.Fprintf(env.Stdout, "Signed out: removed the tokens for %s from this computer.\n"+
		"The server has no way to revoke them yet, so they stay valid there until they expire\n"+
		"(the access token within an hour, the refresh token after 30 days unused).\n", where)
	return nil
}
