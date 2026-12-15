package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/store"
)

// A person's own export holds their drafts, shared and withdrawn entries
// (the last without text), and nothing of anyone else's.
func TestPersonalExport(t *testing.T) {
	e := newEnv(t)
	shared := e.seed(e.ada, "a1", true, "Ada shared finding")
	draft := e.seed(e.ada, "a2", false, "Ada draft finding")
	gone := e.seed(e.ada, "a3", true, "Ada withdrawn finding")
	if _, err := e.st.Withdraw(context.Background(), e.ada.ID, gone, "web"); err != nil {
		t.Fatal(err)
	}
	e.seed(e.bo, "b1", true, "Bo shared finding")
	e.seed(e.bo, "b2", false, "Bo draft finding")
	ada := e.signedIn(e.ada)

	w := ada.do("GET", "/me/export.json", nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" ||
		w.Header().Get("Content-Disposition") != `attachment; filename="nomiso-ada-2026-12-10.json"` {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	var x store.PersonalExport
	if err := json.Unmarshal(w.Body.Bytes(), &x); err != nil {
		t.Fatal(err)
	}
	if x.Format != store.ExportFormat || x.Version != 1 || x.Scope != store.ScopePersonal || x.Person.Name != "ada" {
		t.Fatalf("header: %+v", x)
	}
	status := map[int64]string{}
	for _, en := range x.Entries {
		status[en.ID] = en.Status
		if en.Author != "ada" {
			t.Errorf("entry %d by %s", en.ID, en.Author)
		}
		if en.ID == gone && (en.Title != "" || en.Body != "" || en.Detail != nil) {
			t.Errorf("withdrawn entry has text: %+v", en)
		}
	}
	if len(status) != 3 || status[shared] != "shared" || status[draft] != "draft" || status[gone] != "withdrawn" {
		t.Fatalf("entries: %v", status)
	}
	if strings.Contains(w.Body.String(), "Bo ") || strings.Contains(w.Body.String(), "withdrawn finding") {
		t.Fatal("the export holds another person's entry or withdrawn text")
	}

	w = ada.do("GET", "/me/export.md", nil)
	md := w.Body.String()
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/markdown") {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	for _, want := range []string{"# Nōmiso export: ada", "Ada shared finding", "Ada draft finding", "## Withdrawn: 1", "from claude-chat"} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown lacks %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "Bo ") || strings.Contains(md, "withdrawn finding") {
		t.Fatalf("Markdown holds another person's entry or withdrawn text:\n%s", md)
	}

	for _, target := range []string{"/me/export.json", "/me/export.md"} {
		if w := e.anonymous().do("GET", target, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/signin" {
			t.Errorf("anonymous %s: %d", target, w.Code)
		}
	}
}
