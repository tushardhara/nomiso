package llm

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Model names are config, never code (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/prompts/M1-M3.md, constraint 4):
// no Go file that ships, under cmd/ or internal/, names a Claude model.
// Tests and testdata may.
func TestNoModelNamesInCode(t *testing.T) {
	model := regexp.MustCompile(`(?i)claude-(haiku|sonnet|opus|fable|mythos|instant|[0-9])`)
	for s, want := range map[string]bool{
		`"claude-haiku-5-5"`: true, `"claude-sonnet-5-5"`: true, `"claude-3-haiku"`: true,
		"https://platform.claude.com/docs": false, "claude-api skill": false,
	} {
		if model.MatchString(s) != want {
			t.Fatalf("pattern on %q: %v, want %v", s, !want, want)
		}
	}
	for _, root := range []string{"../../cmd", "../../internal"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "testdata" {
				return filepath.SkipDir
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if m := model.Find(b); m != nil {
				t.Errorf("%s names a model (%s); model names belong in config", path, m)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
