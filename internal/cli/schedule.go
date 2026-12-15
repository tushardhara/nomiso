package cli

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// `nomiso schedule install|uninstall`: the launchd job that runs `nomiso
// flush` every 15 minutes (PRD 11.1, M1 PR 10). On Linux it is a systemd
// user timer instead (systemd.go).
//
// The job is a per-user agent, ~/Library/LaunchAgents/<label>.plist, loaded
// into the person's GUI domain with `launchctl bootstrap gui/<uid> <plist>`
// and removed with `launchctl bootout gui/<uid>/<label>` (launchctl(1) on
// macOS, read 10 Dec 2026). Keys from launchd.plist(5): ProgramArguments
// (the link the hooks use, then "flush"), StartInterval (seconds),
// RunAtLoad (also at login, when launchd loads the agent; the man page
// discourages it for speculative launches, but a flush that finds nothing
// exits at once), EnvironmentVariables, StandardOutPath and
// StandardErrorPath, WorkingDirectory, Umask, ProcessType Background and
// LowPriorityIO.
//
// launchd does not run a login shell, so the job's PATH is the one `nomiso
// schedule install` ran with, recorded in the plist: the summariser (`claude`
// by default, PRD 11.4) must be found on it. XDG_CONFIG_HOME, XDG_STATE_HOME,
// NOMISO_CREDENTIALS and CLAUDE_CONFIG_DIR go in too when set, so flush and
// the summariser read the same files as in the terminal. Nothing secret is
// written to the plist.

// bootstrapRetry is the pause before launchctl bootstrap is tried again:
// right after a bootout, launchd may not have finished removing the job.
var bootstrapRetry = time.Second

const (
	scheduleLabel   = "local.nomiso.flush"
	launchctlPath   = "/bin/launchctl"
	defaultInterval = 15 * time.Minute
)

// scheduleEnvVars are copied into the job's environment when set.
var scheduleEnvVars = []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", EnvCredentials, "CLAUDE_CONFIG_DIR"}

func runLaunchctl(ctx context.Context, args ...string) ([]byte, int, error) {
	return runTool(ctx, launchctlPath, args...)
}

// runTool runs a service manager's tool and returns its combined output and
// exit code; err is set only when it could not run.
func runTool(ctx context.Context, name string, args ...string) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out, ee.ExitCode(), nil
	}
	if err != nil {
		return out, -1, err
	}
	return out, 0, nil
}

func plistPath(getenv func(string) string) (string, error) {
	home, err := homeDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", scheduleLabel+".plist"), nil
}

func (p localPaths) launchdLog() string { return filepath.Join(p.state, "launchd.log") }

func guiDomain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

// job is what the plist says.
type job struct {
	Program  []string
	Env      map[string]string
	Interval time.Duration
	Log      string
	WorkDir  string
}

func (j job) plist() []byte {
	var b bytes.Buffer
	esc := func(s string) string {
		var e bytes.Buffer
		_ = xml.EscapeText(&e, []byte(s))
		return e.String()
	}
	str := func(indent, s string) { fmt.Fprintf(&b, "%s<string>%s</string>\n", indent, esc(s)) }
	key := func(k string) { fmt.Fprintf(&b, "\t<key>%s</key>\n", esc(k)) }
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`)
	key("Label")
	str("\t", scheduleLabel)
	key("ProgramArguments")
	b.WriteString("\t<array>\n")
	for _, a := range j.Program {
		str("\t\t", a)
	}
	b.WriteString("\t</array>\n")
	key("EnvironmentVariables")
	b.WriteString("\t<dict>\n")
	names := make([]string, 0, len(j.Env))
	for k := range j.Env {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, k := range names {
		fmt.Fprintf(&b, "\t\t<key>%s</key>\n", esc(k))
		str("\t\t", j.Env[k])
	}
	b.WriteString("\t</dict>\n")
	key("StartInterval")
	fmt.Fprintf(&b, "\t<integer>%d</integer>\n", int(j.Interval/time.Second))
	key("RunAtLoad")
	b.WriteString("\t<true/>\n")
	key("WorkingDirectory")
	str("\t", j.WorkDir)
	key("StandardOutPath")
	str("\t", j.Log)
	key("StandardErrorPath")
	str("\t", j.Log)
	key("Umask")
	b.WriteString("\t<integer>63</integer>\n") // 077: the log is the person's alone
	key("ProcessType")
	str("\t", "Background")
	key("LowPriorityIO")
	b.WriteString("\t<true/>\n")
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes()
}

// jobPath builds the job's PATH from the current one: absolute entries
// only, each once, then launchd's own default directories.
func jobPath(cur string) string {
	var out []string
	for _, d := range append(filepath.SplitList(cur), "/usr/bin", "/bin", "/usr/sbin", "/sbin") {
		if filepath.IsAbs(d) && !slices.Contains(out, filepath.Clean(d)) {
			out = append(out, filepath.Clean(d))
		}
	}
	return strings.Join(out, string(filepath.ListSeparator))
}

// lookPathIn finds name on the given PATH, as exec.LookPath does on the
// process's own.
func lookPathIn(name, path string) (string, bool) {
	if strings.Contains(name, "/") {
		return name, isExecutable(name)
	}
	for _, d := range filepath.SplitList(path) {
		if d == "" {
			continue
		}
		p := filepath.Join(d, name)
		if isExecutable(p) {
			return p, true
		}
	}
	return "", false
}

func isExecutable(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
}

func runSchedule(ctx context.Context, env Env, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: nomiso schedule install [--every 15m] | uninstall")
	}
	switch args[0] {
	case "install":
		every := defaultInterval
		rest := args[1:]
		for i := 0; i < len(rest); i++ {
			v, ok := strings.CutPrefix(rest[i], "--every=")
			if !ok && rest[i] == "--every" && i+1 < len(rest) {
				i++
				v, ok = rest[i], true
			}
			if !ok {
				return errors.New("usage: nomiso schedule install [--every 15m]")
			}
			d, err := time.ParseDuration(v)
			if err != nil || d < time.Minute {
				return errors.New("--every takes a duration of at least 1m, such as 15m")
			}
			every = d.Truncate(time.Second)
		}
		return scheduleInstall(ctx, env, every)
	case "uninstall":
		if len(args) != 1 {
			return errors.New("usage: nomiso schedule uninstall")
		}
		return scheduleUninstall(ctx, env)
	}
	return fmt.Errorf("nomiso schedule: unknown subcommand %q; want install or uninstall", args[0])
}

func scheduleInstall(ctx context.Context, env Env, every time.Duration) error {
	paths, err := pathsFor(env.Getenv)
	if err != nil {
		return err
	}
	cfg, err := loadConfig(paths)
	if err != nil {
		return err
	}
	shim, target, warn, err := ensureShim(env, paths)
	if err != nil {
		return err
	}
	out := env.Stdout
	if warn != "" {
		fmt.Fprintln(out, "Warning:", warn)
	}
	j := job{Program: []string{shim, "flush"}, Env: map[string]string{"PATH": jobPath(env.Getenv("PATH"))},
		Interval: every, Log: paths.launchdLog(), WorkDir: paths.state}
	if env.GOOS == "linux" {
		j.Log = paths.scheduleLog()
		if err := j.checkSystemd(); err != nil {
			return err
		}
	}
	for _, k := range scheduleEnvVars {
		if v := env.Getenv(k); v != "" {
			j.Env[k] = v
		}
	}
	if err := os.MkdirAll(paths.state, 0o700); err != nil {
		return err
	}
	// The log exists before launchd opens it, so it is 0600 whatever the
	// umask launchd applies.
	f, err := os.OpenFile(j.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	if env.GOOS == "linux" {
		if err := systemdInstall(ctx, env, j, shim, target); err != nil {
			return err
		}
	} else if err := launchdInstall(ctx, env, j, shim, target); err != nil {
		return err
	}
	if p, ok := lookPathIn(cfg.SummarizerCmd[0], j.Env["PATH"]); ok {
		fmt.Fprintf(out, "  The summariser %s is found on the job's PATH (%s).\n", cfg.SummarizerCmd[0], p)
	} else {
		fmt.Fprintf(out, "Warning: the summariser %q is not on this PATH, so flush cannot summarise. Install it (or set\n"+
			"summarizer_cmd in %s), then run nomiso schedule install again from a terminal where it is found.\n",
			cfg.SummarizerCmd[0], paths.configFile())
	}
	return nil
}

func launchdInstall(ctx context.Context, env Env, j job, shim, target string) error {
	plist, err := plistPath(env.Getenv)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		return err
	}
	if err := writeFileMode(plist, j.plist(), 0o644); err != nil {
		return err
	}
	// bootout first, so a second install replaces the loaded job; an error
	// here means it was not loaded.
	_, _, _ = env.Launchctl(ctx, "bootout", guiDomain()+"/"+scheduleLabel)
	var lout []byte
	var code int
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(bootstrapRetry)
		}
		lout, code, err = env.Launchctl(ctx, "bootstrap", guiDomain(), plist)
		if err == nil && code == 0 {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("running launchctl: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("wrote %s, but launchctl bootstrap failed (exit %d): %s", plist, code, strings.TrimSpace(clean(string(lout))))
	}
	out := env.Stdout
	fmt.Fprintf(out, "Scheduled: launchd runs %s flush every %s and at login (job %s).\n", shim, everyText(j.Interval), scheduleLabel)
	fmt.Fprintf(out, "  %s is a link to %s.\n", shim, target)
	fmt.Fprintf(out, "  Plist: %s\n  Log:   %s\n", plist, j.Log)
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func everyText(d time.Duration) string {
	if d%time.Minute == 0 {
		return plural(int(d/time.Minute), "minute", strconv.Itoa(int(d/time.Minute))+" minutes")
	}
	return d.String()
}

func scheduleUninstall(ctx context.Context, env Env) error {
	if env.GOOS == "linux" {
		return systemdUninstall(ctx, env)
	}
	plist, err := plistPath(env.Getenv)
	if err != nil {
		return err
	}
	_, code, err := env.Launchctl(ctx, "bootout", guiDomain()+"/"+scheduleLabel)
	if err != nil {
		return fmt.Errorf("running launchctl: %w", err)
	}
	if err := os.Remove(plist); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if code == 0 {
		fmt.Fprintf(env.Stdout, "Stopped the launchd job %s and removed %s.\n", scheduleLabel, plist)
	} else {
		fmt.Fprintf(env.Stdout, "The launchd job %s was not loaded; removed %s if it was there.\n", scheduleLabel, plist)
	}
	fmt.Fprintln(env.Stdout, "Captures stay in the spool until you run nomiso flush.")
	return nil
}

// plistValue is a property list value: a string (also for integers and
// dates), a bool, an array or a dict.
type plistValue struct {
	str  string
	arr  []plistValue
	dict map[string]plistValue
}

// readJob reads the ProgramArguments and EnvironmentVariables of a plist.
func readJob(path string) (program []string, envVars map[string]string, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	d := xml.NewDecoder(bytes.NewReader(raw))
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return nil, nil, errors.New("no plist dict")
		}
		if err != nil {
			return nil, nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local == "plist" {
			continue
		}
		v, err := decodePlist(d, se)
		if err != nil {
			return nil, nil, err
		}
		if v.dict == nil {
			return nil, nil, errors.New("the plist is not a dict")
		}
		for _, a := range v.dict["ProgramArguments"].arr {
			program = append(program, a.str)
		}
		envVars = map[string]string{}
		for k, e := range v.dict["EnvironmentVariables"].dict {
			envVars[k] = e.str
		}
		return program, envVars, nil
	}
}

func decodePlist(d *xml.Decoder, se xml.StartElement) (plistValue, error) {
	switch se.Name.Local {
	case "array", "dict":
		v := plistValue{}
		if se.Name.Local == "dict" {
			v.dict = map[string]plistValue{}
		}
		key := ""
		for {
			tok, err := d.Token()
			if err != nil {
				return v, err
			}
			switch t := tok.(type) {
			case xml.EndElement:
				return v, nil
			case xml.StartElement:
				if v.dict != nil && t.Name.Local == "key" {
					var k string
					if err := d.DecodeElement(&k, &t); err != nil {
						return v, err
					}
					key = k
					continue
				}
				e, err := decodePlist(d, t)
				if err != nil {
					return v, err
				}
				if v.dict != nil {
					v.dict[key] = e
				} else {
					v.arr = append(v.arr, e)
				}
			}
		}
	case "true", "false":
		return plistValue{str: se.Name.Local}, d.Skip()
	default:
		var s string
		err := d.DecodeElement(&s, &se)
		return plistValue{str: s}, err
	}
}
