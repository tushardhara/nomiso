package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSummarize(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString("person,tool,attempt,topic,seconds,tool_called,correct,confirm_prompt,notes\n")
	// Tushar on Claude: 9 of 10 correct, 12-20 s. Passes.
	for i := 1; i <= 10; i++ {
		correct := "y"
		if i == 10 {
			correct = "n"
		}
		b.WriteString("tushar,claude," + itoa(i) + ",topic," + itoa(10+i) + ",y," + correct + ",y,\n")
	}
	// Akshay on ChatGPT: 10 of 10 but slow (40 s). Fails.
	for i := 1; i <= 10; i++ {
		b.WriteString("akshay,chatgpt," + itoa(i) + ",topic,40,y,y,y,\n")
	}
	write(t, filepath.Join(dir, "sync-timings.csv"), b.String())
	write(t, filepath.Join(dir, "paste-route.csv"),
		"person,chat,seconds,useful_entries,wrong_or_personal,notes\n"+
			"akshay,1,25,2,0,\nakshay,2,20,1,0,\nakshay,3,28,3,0,\nakshay,4,22,1,1,\nakshay,5,26,2,0,\n")
	write(t, filepath.Join(dir, "raw", "oauth.jsonl"),
		`{"event":"register","client_id":"c1","client_name":"x","redirect_uris":["https://claude.ai/api/mcp/auth_callback"]}`+"\n"+
			`{"event":"register","client_id":"c2","client_name":"y","redirect_uris":["https://chatgpt.com/connector_platform_oauth_redirect"]}`+"\n")
	write(t, filepath.Join(dir, "raw", "calls.jsonl"),
		`{"tool":"sync_research","user":"tushar","client_id":"c1","outcome":"ok"}`+"\n"+
			`{"tool":"sync_research","user":"tushar","client_id":"c1","outcome":"tool_error"}`+"\n"+
			`{"tool":"search_brain","user":"tushar","client_id":"c1","outcome":"ok"}`+"\n"+
			`{"tool":"sync_research","user":"akshay","client_id":"c2","outcome":"ok"}`+"\n"+
			`not json`+"\n")

	var out strings.Builder
	if err := run(&out, dir); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"| Tushar | Claude | 9 / 10 | 15 | 1 / 1 |", // median of 11..19 is 15
		"| Akshay | ChatGPT | 10 / 10 | 40 | 1 / 0 |",
		"| Akhil | Claude | untested | untested | 0 / 0 |",
		"| Akshay | 5 | 9 | 1 | 25 |",
		"| Tushar | route A (Claude) | Yes |",
		"| Akshay | route B (paste) | Yes |", // 4 of 5 worked = 80%, median 25 s
		"| Akhil | none | Untested |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q\n%s", want, got)
		}
	}
}

func TestMissingFilesAreUntested(t *testing.T) {
	var out strings.Builder
	if err := run(&out, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "| Tushar | Claude | untested | untested | 0 / 0 |") {
		t.Fatalf("unexpected output:\n%s", out.String())
	}
}

func TestPartialDataNeverPasses(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "sync-timings.csv"),
		"person,tool,attempt,seconds,correct\nakhil,claude,1,10,y\nakhil,claude,2,10,y\nakhil,claude,3,10,y\n")
	var out strings.Builder
	if err := run(&out, dir); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "| Akhil | none | Incomplete: Claude 3/10 attempts |") {
		t.Fatalf("3 of 3 counted as a pass:\n%s", out.String())
	}
}

func TestUnknownPersonRejected(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "sync-timings.csv"), "person,tool,seconds,correct\ntushr,claude,10,y\n")
	var out strings.Builder
	if err := run(&out, dir); err == nil {
		t.Fatal("misspelled person accepted")
	}
}

func TestBadToolRejected(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "sync-timings.csv"), "person,tool,seconds,correct\ntushar,gemini,10,y\n")
	var out strings.Builder
	if err := run(&out, dir); err == nil {
		t.Fatal("unknown tool accepted")
	}
}

func itoa(i int) string { return strconv.Itoa(i) }
