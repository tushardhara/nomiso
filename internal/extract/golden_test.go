package extract

import (
	"os"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/org"
)

// TestPlayablePromptUnchanged freezes the extraction prompt under the
// Playable profile, as written from main at 9ad34b9.
func TestPlayablePromptUnchanged(t *testing.T) {
	want, err := os.ReadFile("testdata/playable_prompt.golden")
	if err != nil {
		t.Fatal(err)
	}
	if got := playable(); got != string(want) {
		t.Errorf("the Playable extraction prompt changed\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func playable() string { return PromptFor(org.Playable) }

// Any other organization's prompt names its team and never Playable.
func TestPromptForOtherOrganizations(t *testing.T) {
	acme, _ := org.New("", "Acme", "")
	for _, o := range []org.Org{{}, acme} {
		p := PromptFor(o)
		if strings.Contains(p, "Playable") || strings.Contains(p, "founder") || !strings.Contains(p, "memory of "+o.Team()+".") {
			t.Errorf("prompt for %q: %s", o.Name, p)
		}
	}
}
