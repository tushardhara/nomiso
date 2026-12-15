package extract

import (
	"os"
	"testing"
)

// TestPlayablePromptUnchanged freezes the extraction prompt under the
// Playable profile, as written from main at 9ad34b9.
func TestPlayablePromptUnchanged(t *testing.T) {
	want, err := os.ReadFile("testdata/playable_prompt.golden")
	if err != nil {
		t.Fatal(err)
	}
	if got := playablePrompt(); got != string(want) {
		t.Errorf("the Playable extraction prompt changed\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func playablePrompt() string { return Prompt }
