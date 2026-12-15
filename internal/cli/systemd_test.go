package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The systemd tests write the units under a temporary XDG_CONFIG_HOME and
// record the systemctl calls; nothing is enabled or started.

func (h *hookEnv) unitDir() string {
	return filepath.Join(h.getenv["XDG_CONFIG_HOME"], "systemd", "user")
}

func TestScheduleSystemdInstall(t *testing.T) {
	h := newHookEnv(t)
	h.goos = "linux"
	claudeDir := h.fakeClaude()
	h.getenv["PATH"] = claudeDir + ":/usr/bin"
	h.getenv["CLAUDE_CONFIG_DIR"] = filepath.Join(h.home, "claude-config")
	out := h.mustRun("schedule", "install")
	shim, log := h.paths.shimPath(), h.paths.scheduleLog()
	for _, want := range []string{"systemd runs " + shim + " flush every 15 minutes and after login (timer nomiso-flush.timer)",
		shim + " is a link to " + h.exe, "Log:   " + log, "The summariser claude is found on the job's PATH"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	calls := [][]string{{"daemon-reload"}, {"daemon-reload"}, {"enable", systemdTimer}, {"restart", systemdTimer}}
	if !slices.EqualFunc(h.systemctl, calls, slices.Equal) || len(h.launchctl) != 0 {
		t.Fatalf("systemctl calls %q, launchctl %q", h.systemctl, h.launchctl)
	}
	service, timer := filepath.Join(h.unitDir(), systemdService), filepath.Join(h.unitDir(), systemdTimer)
	program, env, err := readUnit(service)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(program, []string{shim, "flush"}) {
		t.Fatalf("ExecStart %q", program)
	}
	if want := claudeDir + ":/usr/bin:/bin:/usr/sbin:/sbin"; env["PATH"] != want {
		t.Errorf("PATH %q, want %q", env["PATH"], want)
	}
	for _, k := range scheduleEnvVars {
		if env[k] != h.getenv[k] || env[k] == "" {
			t.Errorf("%s = %q, want %q", k, env[k], h.getenv[k])
		}
	}
	for _, want := range []string{"Type=oneshot\n", "WorkingDirectory=" + h.paths.state + "\n", "StandardOutput=append:" + log + "\n",
		"StandardError=append:" + log + "\n", "UMask=0077\n"} {
		if !strings.Contains(readFile(t, service), want) {
			t.Errorf("service lacks %q:\n%s", want, readFile(t, service))
		}
	}
	for _, want := range []string{"OnStartupSec=1min\n", "OnUnitActiveSec=900s\n", "WantedBy=timers.target\n"} {
		if !strings.Contains(readFile(t, timer), want) {
			t.Errorf("timer lacks %q:\n%s", want, readFile(t, timer))
		}
	}
	if fi, err := os.Stat(log); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("log: %v %v", fi, err)
	}
	systemdVerify(t, service, timer)

	// Again with another interval: the timer is restarted with it.
	h.systemctl = nil
	h.mustRun("schedule", "install", "--every", "30m")
	if !strings.Contains(readFile(t, timer), "OnUnitActiveSec=1800s\n") || !slices.EqualFunc(h.systemctl, calls, slices.Equal) {
		t.Fatalf("reinstall: %q\n%s", h.systemctl, readFile(t, timer))
	}

	h.systemctl = nil
	out = h.mustRun("schedule", "uninstall")
	for _, p := range []string{service, timer} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s left: %v", p, err)
		}
	}
	if !slices.EqualFunc(h.systemctl, [][]string{{"disable", "--now", systemdTimer}, {"daemon-reload"}}, slices.Equal) ||
		!strings.Contains(out, "Stopped the systemd timer nomiso-flush.timer") {
		t.Fatalf("uninstall: %q %s", h.systemctl, out)
	}
}

func TestSystemdUserDir(t *testing.T) {
	env := map[string]string{"HOME": "/home/ada"}
	getenv := func(k string) string { return env[k] }
	if d, _ := systemdUserDir(getenv); d != "/home/ada/.config/systemd/user" {
		t.Fatalf("default: %s", d)
	}
	env["XDG_CONFIG_HOME"] = "/cfg"
	if d, _ := systemdUserDir(getenv); d != "/cfg/systemd/user" {
		t.Fatalf("XDG_CONFIG_HOME: %s", d)
	}
}

// Values with quotes, backslashes, $ and % survive the unit's quoting; a
// state directory the unit cannot hold unquoted is refused.
func TestScheduleSystemdEscapes(t *testing.T) {
	h := newHookEnv(t)
	h.goos = "linux"
	h.getenv["XDG_STATE_HOME"] = filepath.Join(h.home, "state $x y")
	h.paths.state = filepath.Join(h.getenv["XDG_STATE_HOME"], "nomiso")
	odd := filepath.Join(h.home, `a "b" $c %d \e`)
	h.getenv["PATH"] = h.fakeClaude() + ":" + odd
	h.getenv["CLAUDE_CONFIG_DIR"] = odd
	h.mustRun("schedule", "install")
	service := filepath.Join(h.unitDir(), systemdService)
	program, env, err := readUnit(service)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(program, []string{h.paths.shimPath(), "flush"}) || env["CLAUDE_CONFIG_DIR"] != odd || !strings.HasSuffix(env["PATH"], odd+":/usr/bin:/bin:/usr/sbin:/sbin") {
		t.Fatalf("round trip: %q %q", program, env)
	}
	raw := readFile(t, service)
	for _, want := range []string{`ExecStart="` + h.paths.shimPath() + `" "flush"`,
		`Environment="CLAUDE_CONFIG_DIR=` + filepath.Join(h.home, `a \"b\" $c %%d \\e"`)} {
		if !strings.Contains(raw, want) {
			t.Errorf("service lacks %q:\n%s", want, raw)
		}
	}
	systemdVerify(t, service, filepath.Join(h.unitDir(), systemdTimer))

	h.systemctl = nil
	h.getenv["XDG_STATE_HOME"] = filepath.Join(h.home, "100%")
	if code := h.nomiso("schedule", "install"); code != 1 || !strings.Contains(h.stderr.String(), "set XDG_STATE_HOME to a plainer path") || len(h.systemctl) != 0 {
		t.Fatalf("state dir with %%: exit %d %q %s", code, h.systemctl, h.stderr)
	}
}

// Where systemctl --user cannot run or reach a user manager, install writes
// no units, leaves earlier ones alone and prints a crontab line instead.
func TestScheduleSystemdUnavailable(t *testing.T) {
	h := newHookEnv(t)
	h.goos = "linux"
	h.getenv["PATH"] = h.fakeClaude()
	earlier := filepath.Join(h.unitDir(), systemdService)
	writeFile(t, earlier, "an earlier install")
	for _, breakIt := range []func(){
		func() { h.systemErr = exec.ErrNotFound },
		func() { h.systemErr, h.systemRC["daemon-reload"] = nil, 1 },
	} {
		breakIt()
		h.systemctl = nil
		if code := h.nomiso("schedule", "install"); code != 1 {
			t.Fatalf("exit %d", code)
		}
		cron := "*/15 * * * * NOMISO_CREDENTIALS=file PATH=" + shellQuote(jobPath(h.getenv["PATH"]))
		for _, want := range []string{"systemctl --user does not work here", "crontab -e", cron,
			shellQuote(h.paths.shimPath()) + " flush >> " + shellQuote(h.paths.scheduleLog()) + " 2>&1"} {
			if !strings.Contains(h.stderr.String(), want) {
				t.Errorf("stderr lacks %q:\n%s", want, h.stderr)
			}
		}
		if len(h.systemctl) != 1 || readFile(t, earlier) != "an earlier install" {
			t.Fatalf("calls %q; units touched", h.systemctl)
		}
		if _, err := os.Stat(filepath.Join(h.unitDir(), systemdTimer)); !os.IsNotExist(err) {
			t.Fatalf("timer written: %v", err)
		}
	}

	// A user manager that refuses to enable the timer.
	h.systemRC = map[string]int{"enable": 1}
	if code := h.nomiso("schedule", "install"); code != 1 || !strings.Contains(h.stderr.String(), "systemctl --user enable nomiso-flush.timer failed (exit 1): systemctl said no") {
		t.Fatalf("enable refused: exit %d %s", code, h.stderr)
	}

	// Uninstall removes the files even without systemctl.
	h.systemErr = exec.ErrNotFound
	out := h.mustRun("schedule", "uninstall")
	if _, err := os.Stat(earlier); !os.IsNotExist(err) || !strings.Contains(out, "crontab -e") {
		t.Fatalf("uninstall without systemctl: %v %s", err, out)
	}
	h.systemErr, h.systemRC["disable"] = nil, 1
	if out := h.mustRun("schedule", "uninstall"); !strings.Contains(out, "was not enabled") {
		t.Fatalf("uninstall of nothing: %s", out)
	}
}

func TestCronLine(t *testing.T) {
	j := job{Program: []string{"/s/bin/nomiso", "flush"}, Env: map[string]string{"PATH": "/a b:/usr/bin", "X": "50%"},
		Interval: 15 * time.Minute, Log: "/s/schedule.log"}
	if got, want := cronLine(j), `*/15 * * * * PATH='/a b:/usr/bin' X=50\% /s/bin/nomiso flush >> /s/schedule.log 2>&1`; got != want {
		t.Fatalf("cron line\n got %s\nwant %s", got, want)
	}
	j.Interval = 2 * time.Hour
	if got := cronLine(j); !strings.HasPrefix(got, "0 */2 * * * ") {
		t.Fatalf("2h: %s", got)
	}
}

func TestDoctorSystemd(t *testing.T) {
	d := newDoctorEnvOn(t, "linux")
	code, out := d.doctor()
	if code != 0 || strings.Contains(out, "FAIL") || strings.Contains(out, "warn ") || strings.Contains(out, "launchd") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	expect(t, out, "ok    The systemd timer nomiso-flush.timer is enabled and active ("+filepath.Join(d.unitDir(), systemdTimer)+")",
		"ok    The systemd service's PATH finds the summariser")
	if got := d.systemctl[len(d.systemctl)-2:]; !slices.EqualFunc(got, [][]string{{"is-enabled", systemdTimer}, {"is-active", systemdTimer}}, slices.Equal) {
		t.Errorf("systemctl %q", got)
	}

	for _, tc := range []struct {
		name    string
		breakIt func(d *doctorEnv)
		want    string
	}{
		{"timer stopped", func(d *doctorEnv) { d.systemRC["is-active"] = 3 },
			"FAIL  The systemd timer nomiso-flush.timer is written but not enabled and active"},
		{"binary gone", func(d *doctorEnv) { os.Remove(d.exe) }, "FAIL  The systemd service runs"},
		{"PATH lacks claude", func(d *doctorEnv) {
			d.getenv["PATH"] = "/usr/bin:/bin"
			d.mustRun("schedule", "install")
			d.getenv["PATH"] = d.fakeClaude()
		}, `FAIL  The systemd service's PATH does not find the summariser "claude"`},
		{"not installed", func(d *doctorEnv) { d.mustRun("schedule", "uninstall") }, "FAIL  No systemd timer"},
		{"no systemctl, no units", func(d *doctorEnv) {
			d.mustRun("schedule", "uninstall")
			d.systemErr = exec.ErrNotFound
		}, "warn  No systemctl here"},
		{"no systemctl", func(d *doctorEnv) { d.systemErr = errors.New("no bus") }, "warn  Cannot ask systemd whether the timer is on: no bus"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDoctorEnvOn(t, "linux")
			tc.breakIt(d)
			code, out := d.doctor()
			if strings.Contains(tc.want, "FAIL") != (code == 1) {
				t.Errorf("exit %d", code)
			}
			expect(t, out, tc.want)
		})
	}
}

// systemdVerify checks the units with systemd-analyze where there is one.
func systemdVerify(t *testing.T, units ...string) {
	t.Helper()
	sa, err := exec.LookPath("systemd-analyze")
	if err != nil {
		t.Log("no systemd-analyze here; units not verified")
		return
	}
	// Logged, not failed: verify also needs a user runtime directory, which
	// a CI container may lack.
	if out, err := exec.Command(sa, append([]string{"--user", "verify"}, units...)...).CombinedOutput(); err != nil || len(out) > 0 {
		t.Logf("systemd-analyze --user verify: %v\n%s", err, out)
	}
}
