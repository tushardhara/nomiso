package nomisod

import (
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
