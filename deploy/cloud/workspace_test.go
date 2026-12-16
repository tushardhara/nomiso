// Package cloud holds tests for the cloud provisioning kit next to them
// (docs/cloud.md). There is no Go code here. workspace.sh runs against a
// stub docker that logs its calls, so validation, capacity, pause,
// rollback, delete and purge are checked without Docker;
// isolation-test.sh checks the same on a real Docker host.
package cloud

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// stubDocker logs each call to $STUB_LOG, one line, and answers the few
// calls whose output workspace.sh reads.
const stubDocker = `#!/bin/sh
printf '%s\n' "$*" >>"$STUB_LOG"
case "$*" in
*" run "*"--entrypoint sh"*) printf 'SQLITE-COPY' ;;
*" run "*" admin") printf '%s\n' "${STUB_ADMIN_USAGE:-usage: nomisod admin bootstrap NAME EMAIL}" >&2; exit 2 ;;
"exec "*" nomisod admin bootstrap "*) exit "${STUB_BOOTSTRAP_EXIT:-0}" ;;
"inspect "*) echo "running healthy" ;;
esac
exit 0
`

type kit struct {
	t     *testing.T
	dir   string
	state string
	log   string
	env   []string
}

func newKit(t *testing.T) *kit {
	t.Helper()
	dir := t.TempDir()
	k := &kit{t: t, dir: dir, state: filepath.Join(dir, "state"), log: filepath.Join(dir, "docker.log")}
	stub := filepath.Join(dir, "docker")
	if err := os.WriteFile(stub, []byte(stubDocker), 0o700); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(dir, "shared.env")
	if err := os.WriteFile(shared, []byte("NOMISO_MAIL_FROM=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	k.env = append(os.Environ(), "DOCKER="+stub, "STUB_LOG="+k.log, "NOMISO_CLOUD_STATE="+k.state,
		"NOMISO_CLOUD_DOMAIN=example.test", "NOMISO_CLOUD_IMAGE=nomiso:test", "NOMISO_CLOUD_SHARED_ENV="+shared,
		"NOMISO_CLOUD_MAX_WORKSPACES=2")
	return k
}

// run runs workspace.sh with extra environment and returns its exit code,
// stdout and stderr.
func (k *kit) run(extra []string, args ...string) (int, string, string) {
	k.t.Helper()
	cmd := exec.Command("sh", append([]string{"workspace.sh"}, args...)...)
	cmd.Env = append(append([]string{}, k.env...), extra...)
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		k.t.Fatal(err)
	}
	return code, out.String(), errOut.String()
}

func (k *kit) read(name string) string {
	b, _ := os.ReadFile(name)
	return string(b)
}

func (k *kit) calls() string { return k.read(k.log) }

func (k *kit) inventory() string { return k.read(filepath.Join(k.state, "inventory")) }

var createdRE = regexp.MustCompile(`created (w[0-9a-f]{15}) for`)

func (k *kit) create(org, name, email string) string {
	k.t.Helper()
	code, out, errOut := k.run(nil, "create", org, name, email)
	m := createdRE.FindStringSubmatch(out)
	if code != 0 || m == nil {
		k.t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	return m[1]
}

// Bad arguments and settings are refused before docker is called.
func TestValidation(t *testing.T) {
	k := newKit(t)
	for _, c := range []struct {
		extra []string
		args  []string
		code  int
		want  string
	}{
		{nil, []string{"create", `Acme"; rm -rf /`, "ada", "ada@example.com"}, 1, "ORG_NAME"},
		{nil, []string{"create", "Acme\nNOMISO_MAX_PEOPLE=99", "ada", "ada@example.com"}, 1, "ORG_NAME"},
		{nil, []string{"create", "Acme ${HOME}", "ada", "ada@example.com"}, 1, "ORG_NAME"},
		{nil, []string{"create", "Acme", "Ada", "ada@example.com"}, 1, "ADMIN_NAME"},
		{nil, []string{"create", "Acme", "ada", "Ada <ada@example.com>"}, 1, "ADMIN_EMAIL"},
		{nil, []string{"create", "Acme", "ada"}, 2, "usage"},
		{[]string{"NOMISO_CLOUD_DOMAIN=Example.COM"}, []string{"create", "Acme", "ada", "ada@example.com"}, 1, "NOMISO_CLOUD_DOMAIN"},
		{[]string{"NOMISO_CLOUD_IMAGE=nomiso:1 --privileged"}, []string{"create", "Acme", "ada", "ada@example.com"}, 1, "NOMISO_CLOUD_IMAGE"},
		{[]string{"NOMISO_CLOUD_MAX_WORKSPACES=lots"}, []string{"list"}, 1, "NOMISO_CLOUD_MAX_WORKSPACES"},
		{[]string{"NOMISO_CLOUD_LLM_DAILY_TOKENS=0"}, []string{"list"}, 1, "NOMISO_CLOUD_LLM_DAILY_TOKENS"},
		{[]string{"NOMISO_CLOUD_LLM_MONTHLY_TOKENS=1e6"}, []string{"list"}, 1, "NOMISO_CLOUD_LLM_MONTHLY_TOKENS"},
		{nil, []string{"stop", "../w0123456789abcde"}, 1, "ID"},
		{nil, []string{"stop", "w0123456789abcde"}, 1, "no workspace"},
		{nil, []string{"delete", "w0123456789abcde", "-yes"}, 2, "usage"},
		{nil, []string{"purge", "-days", "-1"}, 1, "-days"},
		{nil, []string{"destroy"}, 2, "usage"},
	} {
		code, _, errOut := k.run(c.extra, c.args...)
		if code != c.code || !strings.Contains(errOut, c.want) {
			t.Errorf("%q: exit %d %q, want %d and %q", c.args, code, errOut, c.code, c.want)
		}
	}
	if k.calls() != "" {
		t.Fatalf("docker was called:\n%s", k.calls())
	}

	if err := os.Chmod(filepath.Join(k.dir, "shared.env"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := k.run(nil, "create", "Acme", "ada", "ada@example.com"); code != 1 || !strings.Contains(errOut, "chmod 600") {
		t.Fatalf("world-readable shared env: %d %q", code, errOut)
	}
}

func TestCreateCapacityAndPause(t *testing.T) {
	k := newKit(t)
	id := k.create("Ada's Lab & Co. (test)", "ada", "ada@example.com")
	for _, want := range []string{
		"compose -p nomiso-ws-" + id + " -f ",
		"up -d --wait",
		"exec nomiso-ws-" + id + " nomisod admin bootstrap ada ada@example.com",
		"network connect nomiso-ws-" + id + "_default nomiso-cloud-proxy",
		"exec nomiso-cloud-proxy caddy reload --config /etc/caddy/Caddyfile",
	} {
		if !strings.Contains(k.calls(), want) {
			t.Errorf("no docker call %q in:\n%s", want, k.calls())
		}
	}
	if !regexp.MustCompile(`(?m)^` + id + "\tactive\t\\d+\t\\d{4}-\\d\\d-\\d\\dT[\\d:]+Z\tAda's Lab & Co. \\(test\\)$").MatchString(k.inventory()) {
		t.Errorf("inventory:\n%s", k.inventory())
	}
	route := k.read(filepath.Join(k.state, "routes", id+".caddy"))
	if route != "@ws_"+id+" host "+id+".example.test\nhandle @ws_"+id+" {\n\trequest_header Nomiso-Client-IP {remote_host}\n\treverse_proxy nomiso-ws-"+id+":8080\n}\n" {
		t.Errorf("route:\n%s", route)
	}

	k.create("Second", "bo", "bo@example.com")
	if code, _, errOut := k.run(nil, "create", "Third", "cy", "cy@example.com"); code != 1 || !strings.Contains(errOut, "capacity ceiling reached: 2 of 2") {
		t.Fatalf("over the ceiling: %d %q", code, errOut)
	}
	if code, _, _ := k.run(nil, "pause"); code != 0 {
		t.Fatal("pause")
	}
	more := []string{"NOMISO_CLOUD_MAX_WORKSPACES=10"}
	if code, _, errOut := k.run(more, "create", "Third", "cy", "cy@example.com"); code != 1 || !strings.Contains(errOut, "paused") {
		t.Fatalf("paused: %d %q", code, errOut)
	}
	if _, out, _ := k.run(nil, "list"); !strings.Contains(out, "2 of 2 workspaces used; new workspaces are paused") {
		t.Fatalf("list: %q", out)
	}
	k.run(nil, "resume")
	if code, out, errOut := k.run(more, "create", "Third", "cy", "cy@example.com"); code != 0 {
		t.Fatalf("after resume: %d %q %q", code, out, errOut)
	}
	if code, out, _ := k.run(nil, "health"); code != 0 || strings.Count(out, "\tactive\trunning healthy\trouted\n") != 3 {
		t.Fatalf("health: %d %q", code, out)
	}
}

// A failed bootstrap removes everything the create made.
func TestCreateRollsBack(t *testing.T) {
	k := newKit(t)
	code, _, errOut := k.run([]string{"STUB_BOOTSTRAP_EXIT=1"}, "create", "Acme", "ada", "ada@example.com")
	if code != 1 || !strings.Contains(errOut, "create failed; removing workspace") {
		t.Fatalf("create: %d %q", code, errOut)
	}
	if strings.TrimSpace(k.inventory()) != "" || !strings.Contains(k.calls(), " down -v") {
		t.Fatalf("not rolled back: inventory %q\n%s", k.inventory(), k.calls())
	}
	if routes, _ := filepath.Glob(filepath.Join(k.state, "routes", "*")); len(routes) != 0 {
		t.Fatalf("routes left: %v", routes)
	}
	if _, err := os.Stat(filepath.Join(k.state, "lock")); !os.IsNotExist(err) {
		t.Fatal("lock left behind")
	}

	// A create killed part way leaves a "creating" row; delete clears it.
	row := "w0123456789abcde\tcreating\t1\t2026-12-15T00:00:00Z\tAcme\n"
	if err := os.WriteFile(filepath.Join(k.state, "inventory"), []byte(row), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := k.run(nil, "delete", "w0123456789abcde", "-no-export"); code != 0 || !strings.HasPrefix(out, "deleted w0123456789abcde") {
		t.Fatalf("delete a creating row: %d %q %q", code, out, errOut)
	}
}

func TestExportDeleteAndPurge(t *testing.T) {
	k := newKit(t)
	id := k.create("Acme", "ada", "ada@example.com")

	// An image without nomisod admin backup cannot export, so delete stops.
	if code, _, errOut := k.run(nil, "delete", id); code != 1 || !strings.Contains(errOut, "no 'nomisod admin backup'") {
		t.Fatalf("delete without backup: %d %q", code, errOut)
	}
	if !strings.Contains(k.inventory(), id+"\tactive") {
		t.Fatal("a refused delete changed the workspace")
	}

	// A one-off container that does not run is not taken for an old image.
	if code, _, errOut := k.run([]string{"STUB_ADMIN_USAGE=Error response from daemon: no such image"}, "export", id); code != 1 ||
		!strings.Contains(errOut, "could not run nomisod admin in a one-off container") {
		t.Fatalf("export when the one-off container fails: %d %q", code, errOut)
	}

	// With it, export writes a private file.
	backup := []string{"STUB_ADMIN_USAGE=usage: nomisod admin [-db FILE] backup -out FILE"}
	code, out, errOut := k.run(backup, "export", id)
	files, _ := filepath.Glob(filepath.Join(k.state, "exports", id, "*.db"))
	if code != 0 || len(files) != 1 || !strings.Contains(out, "exported "+id) {
		t.Fatalf("export: %d %q %q %v", code, out, errOut, files)
	}
	if fi, err := os.Stat(files[0]); err != nil || fi.Mode().Perm() != 0o600 || k.read(files[0]) != "SQLITE-COPY" {
		t.Fatalf("export file: %v %v %q", fi.Mode(), err, k.read(files[0]))
	}

	if code, out, errOut := k.run(nil, "delete", id, "-no-export"); code != 0 || !strings.HasPrefix(out, "deleted "+id+": ") ||
		strings.Count(out, "\n") != 1 || !strings.Contains(out, "nomiso-ws-"+id+"_data stays for 30 days (start "+id+" restores it)") {
		t.Fatalf("delete -no-export: %d %q %q", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(k.state, "routes", id+".caddy")); !os.IsNotExist(err) {
		t.Fatal("route left after delete")
	}
	if !strings.Contains(k.calls(), "-f "+filepath.Join(mustAbs(t), "workspace.compose.yaml")+" down\n") {
		t.Fatalf("delete must remove the container but keep the volume:\n%s", k.calls())
	}
	// Inside the recovery window: purge keeps it, and capacity still counts it.
	if _, out, _ := k.run(nil, "purge"); out != "" {
		t.Fatalf("purge inside the window: %q", out)
	}
	if _, out, _ := k.run(nil, "list"); !strings.Contains(out, id+"\tdeleted\t0\t") || !strings.Contains(out, "1 of 2 workspaces used") {
		t.Fatalf("list: %q", out)
	}
	if code, out, _ := k.run(nil, "purge", "-days", "0"); code != 0 || out != "purged "+id+"\n" {
		t.Fatalf("purge: %d %q", code, out)
	}
	if !strings.Contains(k.calls(), "volume rm nomiso-ws-"+id+"_data") {
		t.Fatal("purge did not remove the volume")
	}
	if _, err := os.Stat(filepath.Join(k.state, "exports", id)); !os.IsNotExist(err) {
		t.Fatal("purge left the exports")
	}
	if _, out, _ := k.run(nil, "list"); !strings.Contains(out, "0 of 2 workspaces used") {
		t.Fatalf("list after purge: %q", out)
	}
}

func mustAbs(t *testing.T) string {
	t.Helper()
	d, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// The template keeps each workspace locked down and unreachable except
// through the proxy, and agrees with the route on the client-IP header.
func TestTemplate(t *testing.T) {
	b, err := os.ReadFile("workspace.compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	tpl := string(b)
	var code []string // the lines that are not comments
	for _, l := range strings.Split(tpl, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			code = append(code, l)
		}
	}
	y := strings.Join(code, "\n")
	for _, want := range []string{
		"container_name: nomiso-ws-${NOMISO_WS_ID:?}", "user: \"10101:10101\"", "read_only: true", "cap_drop: [ALL]",
		"security_opt: [no-new-privileges:true]", "cpus: ", "mem_limit: ", "pids_limit: ", "NOMISO_MAX_PEOPLE: \"5\"",
		"NOMISO_HOSTED: \"1\"", "NOMISO_PUBLIC_URL: https://${NOMISO_WS_ID}.${NOMISO_CLOUD_DOMAIN:?}",
		"NOMISO_CLIENT_IP_HEADER: Nomiso-Client-IP",
	} {
		if !strings.Contains(y, want) {
			t.Errorf("workspace.compose.yaml lacks %q", want)
		}
	}
	for _, bad := range []string{"ports:", "expose:", "privileged", "network_mode", "docker.sock", "cap_add", "devices:"} {
		if strings.Contains(y, bad) {
			t.Errorf("workspace.compose.yaml has %q", bad)
		}
	}
	// The only mount is the named volume: no bind mounts.
	if m := regexp.MustCompile(`(?m)^    volumes:\n((?:      - .*\n)+)`).FindStringSubmatch(y); m == nil || m[1] != "      - data:/data\n" {
		t.Errorf("service volumes = %q, want only the named volume data", m)
	}
	sh, err := os.ReadFile("workspace.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sh), "\trequest_header Nomiso-Client-IP {remote_host}\n") {
		t.Error("the route must set the header NOMISO_CLIENT_IP_HEADER names")
	}
	caddy, err := os.ReadFile("Caddyfile.example")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"*.{$NOMISO_CLOUD_DOMAIN} {", "\timport workspaces/*.caddy\n", "\thandle {\n\t\trespond 404\n\t}"} {
		if !strings.Contains(string(caddy), want) {
			t.Errorf("Caddyfile.example lacks %q", want)
		}
	}
	if regexp.MustCompile(`(?m)^\s*log\b`).Match(caddy) {
		t.Error("Caddyfile.example must not log requests: they carry tokens")
	}
}

func TestScriptsParse(t *testing.T) {
	for _, s := range []string{"workspace.sh", "isolation-test.sh"} {
		if out, err := exec.Command("sh", "-n", s).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", s, err, out)
		}
	}
}
