package nomisod

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/config"
)

// docs/configuration.md gives every environment variable nomisod, `nomisod
// admin`, litestream.yml, the nomiso CLI and deploy/cloud/workspace.sh read
// a table row of its own
// (a mention in prose does not count), and marks the retired ones as
// retired on that row.
func TestConfigurationDocListsEveryVariable(t *testing.T) {
	doc := read(t, filepath.Join(root, "docs/configuration.md"))
	vars := readVariables(t)
	for name, where := range scanVariables(t, "./cmd/nomiso") {
		vars[name] = where
	}
	ws := read(t, filepath.Join(root, "deploy/cloud/workspace.sh"))
	n := 0
	for _, m := range regexp.MustCompile(`\$\{(NOMISO_CLOUD_[A-Z_]+)`).FindAllStringSubmatch(ws, -1) {
		vars[m[1]] = "deploy/cloud/workspace.sh"
		n++
	}
	if n == 0 {
		t.Fatal("found no NOMISO_CLOUD_ variable in deploy/cloud/workspace.sh; the scan is broken")
	}
	var missing []string
	for name, where := range vars {
		if !regexp.MustCompile("(?m)^\\| `" + regexp.QuoteMeta(name) + "` \\|").MatchString(doc) {
			missing = append(missing, name+" (read in "+where+")")
		}
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("docs/configuration.md does not list %s", m)
	}
	for _, name := range config.RetiredVars {
		row := regexp.MustCompile("(?m)^\\| `" + name + "` \\|.*$").FindString(doc)
		if !strings.Contains(strings.ToLower(row), "retired") {
			t.Errorf("docs/configuration.md: the row of %s does not say it is retired", name)
		}
	}
}

// Every relative link and image in the repository's Markdown files points
// at a file or folder that exists. External links and #anchors are not
// checked; neither are links inside fenced code blocks.
func TestMarkdownLinksResolve(t *testing.T) {
	link := regexp.MustCompile(`\]\(([^)\s]+)\)|<img [^>]*src="([^"]+)"`)
	fence := regexp.MustCompile("(?s)```.*?```")
	n := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "bin", "dist":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".md") {
			return nil
		}
		n++
		for _, m := range link.FindAllStringSubmatch(fence.ReplaceAllString(read(t, path), ""), -1) {
			target := m[1] + m[2]
			if strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") || strings.HasPrefix(target, "#") {
				continue
			}
			target, _, _ = strings.Cut(target, "#")
			if _, err := os.Stat(filepath.Join(filepath.Dir(path), target)); err != nil {
				t.Errorf("%s links to %s, which does not exist", path, target)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n < 20 {
		t.Fatalf("found only %d Markdown files; the walk is broken", n)
	}
}
