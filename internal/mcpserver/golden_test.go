package mcpserver

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// TestPlayableTextsUnchanged freezes what an assistant reads from this server
// under the Playable profile: the instructions and every tool's name,
// description and input schema, in both capture modes. The golden files were
// written from main at 9ad34b9, before organization profiles existed, so the
// live Playable install sees the same texts after upgrading.
func TestPlayableTextsUnchanged(t *testing.T) {
	for _, mode := range []string{ModeAsk, ModeAsked} {
		t.Run(mode, func(t *testing.T) {
			e := newEnvWith(t, mode, playableConfig)
			cs := e.session(e.connect("ada", "read write"), "")
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			tools, err := cs.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.MarshalIndent(struct {
				Instructions string `json:"instructions"`
				Tools        any    `json:"tools"`
			}{cs.InitializeResult().Instructions, tools.Tools}, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			golden(t, filepath.Join("testdata", "playable_"+mode+".golden"), got)
		})
	}
}

func golden(t *testing.T, path string, got []byte) {
	t.Helper()
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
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
		t.Errorf("%s differs from the frozen Playable texts\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}

// playableConfig selects the Playable profile.
func playableConfig(*Config) {}
