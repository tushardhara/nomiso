package web

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/org"
	"github.com/tushardhara/nomiso/internal/ui"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// TestPlayablePagesUnchanged freezes the pages' words under the Playable
// profile: About, My page, Team and Threads, as written from main at 9ad34b9,
// before organization profiles existed. The redesign of December 2026
// rewrote these files for its markup (classes, wrappers, the stylesheet
// link); their visible text stayed the same. The skip link (readiness PRD
// 9, 16 Dec 2026) added "Skip to content", shown only on keyboard focus,
// and main's id.
func TestPlayablePagesUnchanged(t *testing.T) {
	e := newEnv(t, playableConfig)
	ada := e.signedIn(e.ada)
	for name, target := range map[string]string{"about": "/about", "me": "/", "team": "/team", "threads": "/threads"} {
		w := ada.do("GET", target, nil)
		if w.Code != 200 {
			t.Fatalf("%s: %d", target, w.Code)
		}
		// The CSRF token differs on every run, the stylesheet's version
		// with every style change.
		body := csrfRE.ReplaceAllString(w.Body.String(), `name="csrf" value="CSRF"`)
		body = strings.Replace(body, ui.StyleURL(), "/assets/app.css", 1)
		golden(t, filepath.Join("testdata", "playable_"+name+".golden"), []byte(body))
	}
}

func golden(t *testing.T, path string, got []byte) {
	t.Helper()
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (go test -run %s -update writes it)", err, t.Name())
	}
	if string(got) != string(want) {
		t.Errorf("%s differs from the frozen Playable page\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}

// playableConfig selects the Playable profile.
// The golden files were written with the default zone, UTC.
func playableConfig(c *Config) { c.Org = org.Playable }

// Every page links the stylesheet by its versioned address.
func TestPagesLinkVersionedStylesheet(t *testing.T) {
	e := newEnv(t)
	body := e.signedIn(e.ada).do("GET", "/threads", nil).Body.String()
	if !strings.Contains(body, `href="`+ui.StyleURL()+`"`) || !strings.Contains(ui.StyleURL(), "?v=") {
		t.Fatalf("stylesheet link not versioned:\n%s", body)
	}
}
