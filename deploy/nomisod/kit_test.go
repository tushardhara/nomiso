// Package nomisod holds tests for the deploy kit next to them. There is no Go
// code here, only checks that the kit's files agree with the code and with
// each other, so they cannot drift apart unnoticed:
//   - every environment variable cmd/nomisod (and the packages it imports) or
//     litestream.yml reads is listed in config.env.example or
//     secrets.env.example, and nothing else is;
//   - the examples hold no values, and secrets sit in the secrets file;
//   - the client-IP header compose.yaml names is the one Caddyfile.fragment
//     writes;
//   - the Dockerfile's Go and Litestream versions match go.mod and
//     litestream.yml, and its UID is the one docs/DEPLOY.md prepares;
//   - the shell scripts parse;
//   - docs/configuration.md lists every variable nomisod and the CLI read
//     (docs_test.go).
package nomisod

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/config"
	"github.com/tushardhara/nomiso/internal/llm"
)

const root = "../.."

// exampleVar is one NAME= line of an env example. Documented is true for a
// "# NAME=" line: listed for completeness, but not set in that file.
type exampleVar struct {
	file       string
	value      string
	documented bool
	comment    string // the comment lines just above it
}

var exampleLine = regexp.MustCompile(`^(#\s*)?([A-Z][A-Z0-9_]*)=(.*)$`)

func readExamples(t *testing.T) map[string]exampleVar {
	t.Helper()
	out := map[string]exampleVar{}
	for _, name := range []string{"config.env.example", "secrets.env.example"} {
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		var comment []string
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := sc.Text()
			if m := exampleLine.FindStringSubmatch(line); m != nil {
				if prev, dup := out[m[2]]; dup {
					t.Errorf("%s listed twice (%s and %s)", m[2], prev.file, name)
				}
				out[m[2]] = exampleVar{file: name, value: m[3], documented: m[1] != "", comment: strings.Join(comment, "\n")}
				comment = nil
				continue
			}
			if strings.HasPrefix(line, "#") {
				comment = append(comment, line)
			} else {
				comment = nil
			}
		}
		f.Close()
		if err := sc.Err(); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

var (
	// Literal names passed to the env readers used in this repo.
	envCall = regexp.MustCompile(`\b(?:Getenv|LookupEnv|getenv|envOr)\(\s*"([A-Z][A-Z0-9_]*)"`)
	// Constants that name a variable, such as llm.EnvAPIKey.
	envConst = regexp.MustCompile(`(?m)^\s*(?:const\s+)?Env[A-Za-z0-9]*\s*=\s*"([A-Z][A-Z0-9_]*)"`)
	// A name built at run time from a prefix, such as "NOMISO_LLM_MODEL_" + kind.
	envPrefix = regexp.MustCompile(`"([A-Z][A-Z0-9_]*_)"\s*\+`)
	// ${VAR} in litestream.yml.
	yamlVar = regexp.MustCompile(`\$\{([A-Z][A-Z0-9_]*)\}`)
)

// dynamic expands each known run-time prefix into every name it can make.
var dynamic = map[string]func() []string{
	"NOMISO_LLM_MODEL_": func() []string {
		var names []string
		for _, k := range llm.JobKinds {
			names = append(names, llm.EnvModel(k))
		}
		return names
	},
	"NOMISO_LLM_DAILY_TOKENS_": func() []string {
		var names []string
		for _, k := range llm.JobKinds {
			names = append(names, llm.EnvKindTokens(k))
		}
		return names
	},
}

// readVariables returns every environment variable the server reads: from
// the non-test Go files of cmd/nomisod and each package of this module it
// imports, and from litestream.yml.
func readVariables(t *testing.T) map[string]string {
	t.Helper()
	vars := scanVariables(t, "./cmd/nomisod")
	// Read only to warn that they are retired, from a list the patterns in
	// scanVariables cannot see.
	for _, name := range config.RetiredVars {
		vars[name] = "internal/config (retired)"
	}
	b, err := os.ReadFile(filepath.Join(root, "deploy/litestream/litestream.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue // the comments mention ${VAR} in general
		}
		for _, m := range yamlVar.FindAllStringSubmatch(line, -1) {
			vars[m[1]] = "deploy/litestream/litestream.yml"
		}
	}
	return vars
}

// scanVariables returns every environment variable the non-test Go files of
// pkg, and each package of this module it imports, read.
func scanVariables(t *testing.T, pkg string) map[string]string {
	t.Helper()
	absRoot, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "list", "-deps", "-f", "{{if .Module}}{{if .Module.Main}}{{.Dir}}{{end}}{{end}}", pkg)
	cmd.Dir = absRoot
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	vars := map[string]string{}
	for _, dir := range strings.Fields(string(out)) {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			rel, err := filepath.Rel(absRoot, file)
			if err != nil {
				rel = file
			}
			for _, re := range []*regexp.Regexp{envCall, envConst} {
				for _, m := range re.FindAllStringSubmatch(string(b), -1) {
					vars[m[1]] = rel
				}
			}
			for _, m := range envPrefix.FindAllStringSubmatch(string(b), -1) {
				expand, ok := dynamic[m[1]]
				if !ok {
					t.Errorf("%s builds variable names from %q at run time; add the prefix to dynamic in this test", rel, m[1])
					continue
				}
				for _, name := range expand() {
					vars[name] = rel
				}
			}
		}
	}
	return vars
}

func TestScanFindsKnownVariables(t *testing.T) {
	// If a refactor hides reads from the scan, the drift test below would
	// pass vacuously. These are read today; the scan must see each one.
	vars := readVariables(t)
	for _, name := range []string{
		"NOMISO_PUBLIC_URL", "NOMISO_DB", "NOMISO_CLIENT_IP_HEADER", "RESEND_API_KEY", "NOMISO_MAIL_FROM",
		"NOMISO_DEV_MAILDIR", "ANTHROPIC_API_KEY", "NOMISO_DEV_LLM_REPLAY", "NOMISO_LLM_MODEL_PLACE",
		"R2_BUCKET", "R2_SECRET_ACCESS_KEY", "NOMISO_BACKUP_HEARTBEAT_URL",
		"NOMISO_LLM_DAILY_TOKENS", "NOMISO_LLM_DAILY_TOKENS_REFRESH", "NOMISO_LLM_PRICES",
		"NOMISO_MAIL_PROVIDER", "NOMISO_SMTP_HOST", "NOMISO_SMTP_PASSWORD",
		"NOMISO_LLM_PROVIDER", "OPENAI_API_KEY", "NOMISO_LLM_BASE_URL", "NOMISO_HOSTED", "GEMINI_API_KEY", "NOMISO_OLLAMA_URL",
		"NOMISO_LLM_MODEL_DIGEST", "NOMISO_LLM_DAILY_TOKENS_DIGEST",
	} {
		if _, ok := vars[name]; !ok {
			t.Errorf("the scan no longer finds %s; fix the patterns in this test", name)
		}
	}
}

func TestExamplesListEveryVariable(t *testing.T) {
	vars := readVariables(t)
	ex := readExamples(t)
	var missing []string
	for name, where := range vars {
		if _, ok := ex[name]; !ok {
			missing = append(missing, name+" (read in "+where+")")
		}
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("not in config.env.example or secrets.env.example: %s", m)
	}
	for name, v := range ex {
		if _, ok := vars[name]; !ok {
			t.Errorf("%s lists %s, which nothing reads", v.file, name)
		}
	}
}

// secretName is the naming rule for variables that hold a credential. TOKEN
// as a word (API_TOKEN, TOKEN_ID), not TOKENS, which counts LLM tokens
// (NOMISO_LLM_DAILY_TOKENS).
var secretName = regexp.MustCompile(`(_KEY|_KEY_ID|SECRET|TOKEN(_|$)|PASS|HEARTBEAT_URL)`)

func TestSecretNameRule(t *testing.T) {
	for name, secret := range map[string]bool{
		"ANTHROPIC_API_KEY": true, "R2_ACCESS_KEY_ID": true, "R2_SECRET_ACCESS_KEY": true, "CF_API_TOKEN": true,
		"TOKEN_SECRET": true, "SOME_TOKEN_ID": true, "NOMISO_BACKUP_HEARTBEAT_URL": true, "DB_PASSWORD": true,
		"NOMISO_LLM_DAILY_TOKENS": false, "NOMISO_LLM_DAILY_TOKENS_PLACE": false, "NOMISO_PUBLIC_URL": false,
	} {
		if secretName.MatchString(name) != secret {
			t.Errorf("secretName on %s: %v, want %v", name, !secret, secret)
		}
	}
}

func TestExamplesHoldNoValuesAndSeparateSecrets(t *testing.T) {
	for name, v := range readExamples(t) {
		if v.value != "" {
			t.Errorf("%s: %s has a value; examples stay empty", v.file, name)
		}
		if strings.TrimSpace(v.comment) == "" {
			t.Errorf("%s: %s has no comment above it", v.file, name)
		}
		isSecretFile := v.file == "secrets.env.example"
		if secretName.MatchString(name) && (!isSecretFile || v.documented) {
			t.Errorf("%s looks like a secret but is not set in secrets.env.example", name)
		}
		if isSecretFile && !strings.Contains(v.comment, "SECRET") {
			t.Errorf("secrets.env.example: the comment above %s does not mark it SECRET", name)
		}
	}
}

// A "# NAME=" line says the variable is set somewhere else. Check it is.
func TestDocumentedVariablesAreSetElsewhere(t *testing.T) {
	compose := read(t, "compose.yaml")
	dockerfile := read(t, "Dockerfile")
	for name, v := range readExamples(t) {
		if !v.documented {
			continue
		}
		switch {
		case strings.HasPrefix(name, "NOMISO_DEV_"):
			if !strings.Contains(v.comment, "never on the server") {
				t.Errorf("%s: say it is never set on the server", name)
			}
		case regexp.MustCompile(`(?m)^\s+` + name + `: \S`).MatchString(compose):
		case regexp.MustCompile(`(?m)^ENV ` + name + `=\S`).MatchString(dockerfile):
		default:
			t.Errorf("%s is documented as set elsewhere, but neither compose.yaml nor the Dockerfile sets it", name)
		}
	}
}

func TestClientIPHeaderMatchesFragment(t *testing.T) {
	m := regexp.MustCompile(`(?m)^\s+NOMISO_CLIENT_IP_HEADER: (\S+)$`).FindStringSubmatch(read(t, "compose.yaml"))
	if m == nil {
		t.Fatal("compose.yaml does not set NOMISO_CLIENT_IP_HEADER")
	}
	header := m[1]
	frag := read(t, "Caddyfile.fragment")
	always := "request_header " + header + " {remote_host}"
	viaCF := "request_header @cloudflare " + header + " {header.CF-Connecting-IP}"
	i, j := strings.Index(frag, always), strings.Index(frag, viaCF)
	if i < 0 || j < 0 {
		t.Fatalf("Caddyfile.fragment must contain %q and then %q", always, viaCF)
	}
	if j < i {
		t.Error("the @cloudflare line must come after the unconditional one, inside route")
	}
	if r := strings.Index(frag, "route {"); r < 0 || r > i {
		t.Error("the request_header lines must be inside route, which keeps their order")
	}
	if !strings.Contains(frag, "@cloudflare {") || strings.Count(frag, "\t\tremote_ip ") != 2 {
		t.Error("expected one @cloudflare matcher with an IPv4 and an IPv6 remote_ip line")
	}
}

func TestFragmentMarkers(t *testing.T) {
	frag := read(t, "Caddyfile.fragment")
	// https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/HOSTING.md removes the M0 stub's block with
	// awk '/^# BEGIN nomiso/{skip=1} ... /^# END nomiso/{skip=0}'. Lines that
	// match those patterns here would be cut with it.
	if regexp.MustCompile(`(?m)^# (BEGIN|END) nomiso`).MatchString(frag) {
		t.Error("Caddyfile.fragment uses the M0 stub's markers; the stub's removal would cut it")
	}
	if strings.Count(frag, "\n# >>> nomisod") != 0 || !strings.HasPrefix(frag, "# >>> nomisod") || strings.Count(frag, "# <<< nomisod") != 1 {
		t.Error("Caddyfile.fragment must start with one '# >>> nomisod' line and end with one '# <<< nomisod' line")
	}
	// DEPLOY.md's sed replaces exactly this line with the real host.
	if !regexp.MustCompile(`(?m)^nomisod\.example\.com \{$`).MatchString(frag) {
		t.Error("the site address line must be exactly 'nomisod.example.com {'")
	}
}

func TestDockerfileVersions(t *testing.T) {
	dockerfile := read(t, "Dockerfile")
	gomod := read(t, filepath.Join(root, "go.mod"))
	want := regexp.MustCompile(`(?m)^go (\d+\.\d+)`).FindStringSubmatch(gomod)
	got := regexp.MustCompile(`(?m)^FROM \S+ golang:(\d+\.\d+)\.\d+-`).FindStringSubmatch(dockerfile)
	if want == nil || got == nil || got[1] != want[1] {
		t.Errorf("the Dockerfile's Go image (%v) must be on go.mod's Go line (%v)", got, want)
	}
	tested := regexp.MustCompile(`Written for Litestream v(\S+)`).FindStringSubmatch(read(t, filepath.Join(root, "deploy/litestream/litestream.yml")))
	pinned := regexp.MustCompile(`(?m)^ARG LITESTREAM_VERSION=(\S+)$`).FindStringSubmatch(dockerfile)
	if tested == nil || pinned == nil || pinned[1] != tested[1] {
		t.Errorf("the Dockerfile's Litestream (%v) must be the version litestream.yml was written for (%v)", pinned, tested)
	}
	for _, arch := range []string{"AMD64", "ARM64"} {
		if !regexp.MustCompile(`(?m)^ARG LITESTREAM_SHA256_` + arch + `=[0-9a-f]{64}$`).MatchString(dockerfile) {
			t.Errorf("no SHA-256 pinned for Litestream on %s", arch)
		}
	}
	for _, from := range regexp.MustCompile(`(?m)^FROM .*$`).FindAllString(dockerfile, -1) {
		if !strings.Contains(from, "@sha256:") {
			t.Errorf("base image not pinned by digest: %s", from)
		}
	}
}

func TestUIDMatchesRunbook(t *testing.T) {
	m := regexp.MustCompile(`(?m)^USER (\d+):(\d+)$`).FindStringSubmatch(read(t, "Dockerfile"))
	if m == nil || m[1] != m[2] {
		t.Fatalf("the Dockerfile needs USER <uid>:<same gid>, got %v", m)
	}
	runbook := read(t, filepath.Join(root, "docs/DEPLOY.md"))
	if !strings.Contains(runbook, "install -d -o "+m[1]+" -g "+m[1]+" ") {
		t.Errorf("docs/DEPLOY.md does not create the data directory for UID %s", m[1])
	}
	if !strings.Contains(runbook, "getent passwd "+m[1]) {
		t.Errorf("docs/DEPLOY.md step 0 does not check that UID %s is free", m[1])
	}
}

func TestScriptsParse(t *testing.T) {
	for _, s := range []string{"remote.sh", "check.sh", "ipcheck.sh"} {
		if out, err := exec.Command("sh", "-n", s).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", s, err, out)
		}
	}
	// The scripts print only status codes; none may echo a secret's name
	// into a remote command line.
	for _, s := range []string{"remote.sh", "check.sh", "ipcheck.sh"} {
		b := read(t, s)
		for _, secret := range []string{"RESEND_API_KEY", "ANTHROPIC_API_KEY", "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY"} {
			if strings.Contains(b, secret) {
				t.Errorf("%s mentions %s; secrets never pass through these scripts", s, secret)
			}
		}
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The image's build context (Dockerfile.dockerignore) leaves out test files
// and every testdata directory, so a file the server binary embeds must live
// elsewhere, or the image build fails (found on the first deploy, 10 Dec 2026:
// the benchmark's queries were embedded from testdata).
func TestEmbedsAreInTheBuildContext(t *testing.T) {
	ignore := read(t, "Dockerfile.dockerignore")
	for _, rule := range []string{"**/*_test.go", "**/testdata/"} {
		if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(rule) + `$`).MatchString(ignore) {
			t.Fatalf("Dockerfile.dockerignore no longer has %q: update this test", rule)
		}
	}
	directive := regexp.MustCompile(`(?m)^//go:embed (.+)$`)
	found := 0
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			for _, m := range directive.FindAllStringSubmatch(read(t, path), -1) {
				for _, pattern := range strings.Fields(m[1]) {
					found++
					if pattern == "testdata" || strings.HasPrefix(pattern, "testdata/") || strings.Contains(pattern, "/testdata/") {
						t.Errorf("%s embeds %s, which the image build context leaves out", path, pattern)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if found == 0 {
		t.Fatal("found no //go:embed directive; the scan is broken")
	}
}

// remote.sh, check.sh and ipcheck.sh source the private site.env with sh, so
// the example must source cleanly and keep its values whole (the sender has
// spaces, < and >, which broke sourcing until it was quoted).
func TestSiteEnvExampleSources(t *testing.T) {
	out, err := exec.Command("sh", "-ec", `. ./site.env.example; printf '%s|%s' "$NOMISOD_MAIL_FROM" "$NOMISOD_HOST"`).CombinedOutput()
	if err != nil {
		t.Fatalf("sourcing site.env.example failed: %v: %s", err, out)
	}
	if got, want := string(out), "Nomiso <signin@mail.example.com>|nomisod.example.com"; got != want {
		t.Errorf("site.env.example sourced to %q, want %q", got, want)
	}
}
