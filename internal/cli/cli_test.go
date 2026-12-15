package cli

import (
	"slices"
	"strings"
	"testing"
)

// The CLI runs on macOS and Linux only; a hook still exits 0 elsewhere.
func TestUnsupportedOS(t *testing.T) {
	h := newHookEnv(t)
	h.goos = "windows"
	for _, args := range [][]string{{"login"}, {"doctor"}, {"flush"}, {"hook", "install"}, {"schedule", "uninstall"}, {"pause"}} {
		if code := h.nomiso(args...); code != 1 || !strings.Contains(h.stderr.String(), "windows is not supported; the nomiso CLI runs on macOS and Linux") {
			t.Errorf("%q: exit %d %s", args, code, h.stderr)
		}
	}
	if code := h.nomiso("version"); code != 0 {
		t.Errorf("version: exit %d", code)
	}
	if code := h.nomiso("capture"); code != 0 || h.stdout.Len() != 0 {
		t.Errorf("capture: exit %d %q", code, h.stdout)
	}
}

func TestBrowserCommand(t *testing.T) {
	u := "https://nomiso.example.com/authorize?x=1"
	if c := browserCommand("darwin", u); !slices.Equal(c.Args, []string{"/usr/bin/open", u}) {
		t.Errorf("darwin: %q", c.Args)
	}
	if c := browserCommand("linux", u); !slices.Equal(c.Args, []string{"xdg-open", u}) {
		t.Errorf("linux: %q", c.Args)
	}
	if c := browserCommand("windows", u); c != nil {
		t.Errorf("windows: %q", c.Args)
	}
}
