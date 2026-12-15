package nomisod

// Checks on the standalone install at the repo root (Dockerfile,
// compose.yaml, env.example, the workflows and their scripts). They live
// here to share the variable scan with the deploy kit's checks.

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// env.example and examples/playable/env.example list only variables
// nomisod reads (or Compose, for the image tag), with no values.
func TestStandaloneEnvExample(t *testing.T) {
	vars := readVariables(t)
	if !strings.Contains(read(t, filepath.Join(root, "compose.yaml")), "${NOMISO_VERSION:-") {
		t.Error("compose.yaml no longer reads NOMISO_VERSION; update env.example and this test")
	}
	vars["NOMISO_VERSION"] = "compose.yaml"
	for _, name := range []string{"env.example", "examples/playable/env.example"} {
		n := 0
		for _, line := range strings.Split(read(t, filepath.Join(root, name)), "\n") {
			m := exampleLine.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			n++
			if _, ok := vars[m[2]]; !ok {
				t.Errorf("%s lists %s, which nothing reads", name, m[2])
			}
			if m[3] != "" {
				t.Errorf("%s: %s has a value; examples stay empty", name, m[2])
			}
		}
		if n == 0 {
			t.Fatalf("%s lists no variables; the scan is broken", name)
		}
	}
}

// The root Dockerfile's images are pinned by digest, its Go is on go.mod's
// line, and the workflows build with the same Go.
func TestStandaloneGoVersions(t *testing.T) {
	dockerfile := read(t, filepath.Join(root, "Dockerfile"))
	for _, from := range regexp.MustCompile(`(?m)^FROM .*$`).FindAllString(dockerfile, -1) {
		if !strings.Contains(from, "@sha256:") {
			t.Errorf("Dockerfile: base image not pinned by digest: %s", from)
		}
	}
	image := regexp.MustCompile(`(?m)^FROM \S+ golang:((\d+\.\d+)\.\d+)-`).FindStringSubmatch(dockerfile)
	line := regexp.MustCompile(`(?m)^go (\d+\.\d+)`).FindStringSubmatch(read(t, filepath.Join(root, "go.mod")))
	if image == nil || line == nil || image[2] != line[1] {
		t.Fatalf("the Dockerfile's Go image (%v) must be on go.mod's Go line (%v)", image, line)
	}
	for _, wf := range []string{"ci.yml", "release.yml"} {
		got := regexp.MustCompile(`go-version: "([^"]*)"`).FindAllStringSubmatch(read(t, filepath.Join(root, ".github/workflows", wf)), -1)
		if len(got) == 0 {
			t.Errorf("%s sets no go-version", wf)
		}
		for _, g := range got {
			if g[1] != image[1] {
				t.Errorf("%s builds with Go %s, the Dockerfile with %s", wf, g[1], image[1])
			}
		}
	}
}

func TestStandaloneScriptsParse(t *testing.T) {
	for _, s := range []string{"scripts/compose-smoke.sh", "scripts/release-build.sh"} {
		if out, err := exec.Command("sh", "-n", filepath.Join(root, s)).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", s, err, out)
		}
	}
}
