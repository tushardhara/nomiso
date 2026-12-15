package nomisod

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/config"
)

// docs/configuration.md names every environment variable nomisod, `nomisod
// admin`, litestream.yml and the nomiso CLI read, each in backticks, and
// marks the retired ones as retired on their own table row.
func TestConfigurationDocListsEveryVariable(t *testing.T) {
	doc := read(t, filepath.Join(root, "docs/configuration.md"))
	vars := readVariables(t)
	for name, where := range scanVariables(t, "./cmd/nomiso") {
		vars[name] = where
	}
	var missing []string
	for name, where := range vars {
		if !strings.Contains(doc, "`"+name+"`") {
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
