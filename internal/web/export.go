package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/tushardhara/nomiso/internal/store"
)

// Personal export (open-source PRD section 3): the signed-in person downloads
// their own entries, drafts included, as JSON (docs/export-format.md, scope
// personal) or Markdown. It is their authorized private export, so drafts
// belong in it; nobody else's entries are read.

func (h *Handler) exportJSON(w http.ResponseWriter, r request) {
	x, ok := h.personalExport(w, r)
	if !ok {
		return
	}
	b, err := json.MarshalIndent(x, "", "  ")
	if err != nil {
		h.fail(w, "prepare your export", err)
		return
	}
	download(w, "application/json", exportName(x, "json"), append(b, '\n'))
}

func (h *Handler) exportMarkdown(w http.ResponseWriter, r request) {
	x, ok := h.personalExport(w, r)
	if !ok {
		return
	}
	download(w, "text/markdown; charset=utf-8", exportName(x, "md"), []byte(personalMarkdown(x)))
}

func (h *Handler) personalExport(w http.ResponseWriter, r request) (store.PersonalExport, bool) {
	x, err := h.cfg.Store.ExportPersonal(r.Context(), r.person.ID)
	if err != nil {
		h.fail(w, "prepare your export", err)
		return store.PersonalExport{}, false
	}
	return x, true
}

// exportName is nomiso-NAME-YYYY-MM-DD.EXT; a name is [a-z0-9-] only.
func exportName(x store.PersonalExport, ext string) string {
	return fmt.Sprintf("nomiso-%s-%s.%s", x.Person.Name, x.ExportedAt[:10], ext)
}

func download(w http.ResponseWriter, contentType, name string, b []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	_, _ = w.Write(b)
}

// personalMarkdown is the same export for reading: drafts, shared and
// withdrawn entries, newest last, each with where it came from.
func personalMarkdown(x store.PersonalExport) string {
	sources := map[int64]string{}
	for _, c := range x.Captures {
		sources[c.ID] = c.Source
	}
	threads := map[int64]string{}
	for _, t := range x.Threads {
		threads[t.ID] = t.Title
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Nōmiso export: %s\n\nExported %s (UTC). Your own entries, drafts included. Withdrawn entries keep their number and dates, not their text. "+
		"The JSON download holds the same entries in the format of docs/export-format.md.\n", x.Person.Name, x.ExportedAt)
	for _, sec := range []struct{ status, heading string }{
		{store.StatusDraft, "Drafts (only you can see these)"},
		{store.StatusShared, "Shared with the team"},
		{store.StatusWithdrawn, "Withdrawn"},
	} {
		var es []store.ExportEntry
		for _, e := range x.Entries {
			if e.Status == sec.status {
				es = append(es, e)
			}
		}
		fmt.Fprintf(&b, "\n## %s: %d\n", sec.heading, len(es))
		for _, e := range es {
			meta := []string{e.Kind, e.Evidence, "saved " + e.Created + " from " + sources[e.CaptureID]}
			if e.SharedAt != nil {
				meta = append(meta, "shared "+*e.SharedAt)
			}
			if e.ThreadID != nil {
				meta = append(meta, "thread: "+threads[*e.ThreadID])
			}
			if e.ConfirmedBy != nil {
				meta = append(meta, "confirmed by "+*e.ConfirmedBy)
			}
			if e.Resolved {
				meta = append(meta, "resolved")
			}
			if e.SupersededBy != nil {
				meta = append(meta, fmt.Sprintf("replaced by #%d", *e.SupersededBy))
			}
			if e.Status == store.StatusWithdrawn {
				fmt.Fprintf(&b, "\n- #%d · %s\n", e.ID, strings.Join(meta, " · "))
				continue
			}
			fmt.Fprintf(&b, "\n### #%d %s\n\n%s\n\n%s\n", e.ID, e.Title, strings.Join(meta, " · "), e.Body)
			if e.Detail != nil && *e.Detail != "" {
				fmt.Fprintf(&b, "\nDetail:\n\n%s\n", *e.Detail)
			}
		}
	}
	return b.String()
}
