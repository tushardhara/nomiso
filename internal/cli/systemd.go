package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The Linux schedule: a systemd user timer that runs `nomiso flush`, as the
// launchd job does on macOS (schedule.go). From the systemd man pages
// (freedesktop.org/software/systemd/man/latest, read 15 Dec 2026):
//
//   - systemd.unit(5): user units are read from
//     $XDG_CONFIG_HOME/systemd/user or $HOME/.config/systemd/user; "%%"
//     stands for a single "%" where specifiers are expanded.
//   - systemd.timer(5): OnStartupSec= counts from when the service manager
//     started, which for the per-user manager is the first login; a timer
//     whose OnStartupSec= is already past when it is activated "will
//     immediately elapse", so (re)starting the timer runs flush at once, like
//     launchd's RunAtLoad. OnUnitActiveSec= repeats it like StartInterval.
//     Persistent= "only has an effect on timers configured with OnCalendar=",
//     which cannot express every --every, so it is not used.
//   - systemd.service(5): Type=oneshot has no start timeout by default, so a
//     long summariser run is not killed. ExecStart= is unquoted by
//     systemd.syntax(7) and expands $ in the arguments, so a literal $ there
//     is written "$$"; the program itself "may not be a variable", and
//     systemd-analyze verify (systemd 255) reads "$$" in it literally, so
//     it is not doubled there.
//   - systemd.exec(5): Environment= takes quoted "NAME=value" assignments;
//     "$" has no special meaning there, but specifiers are expanded.
//     StandardOutput=append:path appends to a file. UMask=, Nice= and
//     IOSchedulingClass=idle match the plist's Umask and background
//     priority.
//   - systemctl(1): is-enabled and is-active exit 0 when the unit is enabled
//     or active; enable does not start a unit, so install restarts the timer,
//     which also picks up a new interval.
//
// Without lingering (loginctl enable-linger) the user manager, and so the
// timer, runs only while the person is logged in; docs/cli.md says so.

const (
	systemdService = "nomiso-flush.service"
	systemdTimer   = "nomiso-flush.timer"
)

func runSystemctl(ctx context.Context, args ...string) ([]byte, int, error) {
	return runTool(ctx, "systemctl", append([]string{"--user"}, args...)...)
}

// scheduleLog is the output of the scheduled nomiso flush on Linux.
func (p localPaths) scheduleLog() string { return filepath.Join(p.state, "schedule.log") }

// systemdUserDir is where the person's own unit files go.
func systemdUserDir(getenv func(string) string) (string, error) {
	if dir := getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "systemd", "user"), nil
	}
	home, err := homeDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "systemd", "user"), nil
}

// checkSystemd refuses paths that the unit writes unquoted: whether
// WorkingDirectory= and StandardOutput= expand specifiers or unquote is not
// stated in systemd.exec(5), so a path with % or quotes stays out.
func (j job) checkSystemd() error {
	for _, p := range []string{j.WorkDir, j.Log} {
		if strings.ContainsAny(p, "%\"'\\\n\r\t") {
			return fmt.Errorf("the state directory %q holds a %%, a quote, a backslash or a control character, "+
				"which a systemd unit cannot hold; set XDG_STATE_HOME to a plainer path", j.WorkDir)
		}
	}
	return nil
}

// systemdQuote writes s as one double-quoted item of systemd.syntax(7),
// with % doubled for specifier expansion.
func systemdQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "\n", `\n`).Replace(s) + `"`
}

// systemdItems reads back a line that systemdQuote wrote.
func systemdItems(s string) []string {
	var items []string
	for {
		s = strings.TrimLeft(s, " \t")
		if s == "" {
			return items
		}
		if s[0] != '"' {
			w, rest, _ := strings.Cut(s, " ")
			items, s = append(items, w), rest
			continue
		}
		var b strings.Builder
		i := 1
		for ; i < len(s) && s[i] != '"'; i++ {
			switch {
			case s[i] == '\\' && i+1 < len(s):
				i++
				if s[i] == 'n' {
					b.WriteByte('\n')
					continue
				}
			case s[i] == '%' && i+1 < len(s) && s[i+1] == '%':
				i++
			}
			b.WriteByte(s[i])
		}
		items, s = append(items, b.String()), s[min(i+1, len(s)):]
	}
}

const unitHeader = "# Written by nomiso schedule install; nomiso schedule uninstall removes it.\n"

func (j job) serviceUnit() []byte {
	var b strings.Builder
	b.WriteString(unitHeader)
	b.WriteString("[Unit]\nDescription=nomiso flush: summarise captured coding sessions and upload the entries\n\n[Service]\nType=oneshot\nExecStart=")
	for i, a := range j.Program {
		if i > 0 {
			b.WriteByte(' ')
		}
		if i > 0 {
			a = strings.ReplaceAll(a, "$", "$$")
		}
		b.WriteString(systemdQuote(a))
	}
	b.WriteByte('\n')
	names := make([]string, 0, len(j.Env))
	for k := range j.Env {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, k := range names {
		fmt.Fprintf(&b, "Environment=%s\n", systemdQuote(k+"="+j.Env[k]))
	}
	fmt.Fprintf(&b, "WorkingDirectory=%s\nStandardOutput=append:%s\nStandardError=append:%s\n", j.WorkDir, j.Log, j.Log)
	b.WriteString("UMask=0077\nNice=10\nIOSchedulingClass=idle\n")
	return []byte(b.String())
}

func (j job) timerUnit() []byte {
	return fmt.Appendf(nil, "%s[Unit]\nDescription=Run nomiso flush every %s and after login\n\n"+
		"[Timer]\nOnStartupSec=1min\nOnUnitActiveSec=%ds\n\n[Install]\nWantedBy=timers.target\n",
		unitHeader, everyText(j.Interval), int(j.Interval/time.Second))
}

// readUnit reads the ExecStart= and Environment= of a service nomiso wrote.
func readUnit(path string) (program []string, envVars map[string]string, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	envVars = map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "ExecStart":
			for i, a := range systemdItems(v) {
				if i > 0 {
					a = strings.ReplaceAll(a, "$$", "$")
				}
				program = append(program, a)
			}
		case "Environment":
			for _, a := range systemdItems(v) {
				name, val, _ := strings.Cut(a, "=")
				envVars[name] = val
			}
		}
	}
	return program, envVars, nil
}

// cronLine is the crontab(5) line that does what the timer does, for where
// systemd --user is not available. % is a newline in a crontab command
// unless escaped.
// shortcut: exact only when --every divides an hour or is whole hours under
// a day (45m gives uneven gaps, 90m hourly); compute times if anyone asks.
func cronLine(j job) string {
	m := max(1, int(j.Interval/time.Minute))
	when := fmt.Sprintf("*/%d * * * *", m)
	if m >= 60 {
		when = fmt.Sprintf("0 */%d * * *", m/60)
	}
	var cmd []string
	names := make([]string, 0, len(j.Env))
	for k := range j.Env {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, k := range names {
		cmd = append(cmd, k+"="+shellQuote(j.Env[k]))
	}
	for _, a := range j.Program {
		cmd = append(cmd, shellQuote(a))
	}
	cmd = append(cmd, ">>", shellQuote(j.Log), "2>&1")
	return when + " " + strings.ReplaceAll(strings.Join(cmd, " "), "%", `\%`)
}

func systemdInstall(ctx context.Context, env Env, j job, shim, target string) error {
	dir, err := systemdUserDir(env.Getenv)
	if err != nil {
		return err
	}
	// Ask the user manager first, so a computer without one is left as it
	// was: no unit files, and no working units of an earlier install removed.
	if out, code, err := env.Systemctl(ctx, "daemon-reload"); err != nil || code != 0 {
		why := ""
		if err != nil {
			why = err.Error()
		} else {
			why = fmt.Sprintf("exit %d: %s", code, firstLine(out))
		}
		return fmt.Errorf("systemctl --user does not work here (%s), so no timer was set up.\n"+
			"Run nomiso flush from cron instead: type crontab -e and add this line:\n\n    %s\n\n"+
			"(Or, if a systemd user manager should be running, log in to a desktop or run loginctl enable-linger, then try again.)",
			why, cronLine(j))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	service, timer := filepath.Join(dir, systemdService), filepath.Join(dir, systemdTimer)
	if err := writeFileMode(service, j.serviceUnit(), 0o644); err != nil {
		return err
	}
	if err := writeFileMode(timer, j.timerUnit(), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", systemdTimer}, {"restart", systemdTimer}} {
		out, code, err := env.Systemctl(ctx, args...)
		if err != nil {
			return fmt.Errorf("running systemctl: %w", err)
		}
		if code != 0 {
			return fmt.Errorf("wrote %s, but systemctl --user %s failed (exit %d): %s", timer, strings.Join(args, " "), code, firstLine(out))
		}
	}
	out := env.Stdout
	fmt.Fprintf(out, "Scheduled: systemd runs %s flush every %s and after login (timer %s).\n", shim, everyText(j.Interval), systemdTimer)
	fmt.Fprintf(out, "  %s is a link to %s.\n", shim, target)
	fmt.Fprintf(out, "  Units: %s\n         %s\n  Log:   %s\n", service, timer, j.Log)
	return nil
}

func systemdUninstall(ctx context.Context, env Env) error {
	dir, err := systemdUserDir(env.Getenv)
	if err != nil {
		return err
	}
	_, code, runErr := env.Systemctl(ctx, "disable", "--now", systemdTimer)
	// The files go even when systemctl cannot run: they are nomiso's own.
	for _, name := range []string{systemdTimer, systemdService} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	out := env.Stdout
	switch {
	case runErr != nil:
		fmt.Fprintf(out, "Could not run systemctl --user (%v); removed %s and %s from %s if they were there.\n"+
			"If a crontab line runs nomiso flush, remove it with crontab -e.\n", runErr, systemdTimer, systemdService, dir)
	case code == 0:
		_, _, _ = env.Systemctl(ctx, "daemon-reload")
		fmt.Fprintf(out, "Stopped the systemd timer %s and removed its units from %s.\n", systemdTimer, dir)
	default:
		_, _, _ = env.Systemctl(ctx, "daemon-reload")
		fmt.Fprintf(out, "The systemd timer %s was not enabled; removed its units from %s if they were there.\n"+
			"If a crontab line runs nomiso flush, remove it with crontab -e.\n", systemdTimer, dir)
	}
	fmt.Fprintln(out, "Captures stay in the spool until you run nomiso flush.")
	return nil
}
