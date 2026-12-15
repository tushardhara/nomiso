package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/tushardhara/nomiso/internal/org"
	"github.com/tushardhara/nomiso/internal/store"
)

// recentShared is how many of the person's shared entries My page lists.
const recentShared = 50

type entryRow struct {
	ID                                  int64
	Kind, Evidence, Title, Body, Detail string
	Source, When                        string
	Proposed                            bool // an unconfirmed decision
}

type captureRow struct{ Source, Last string }

type meData struct {
	base
	Msg string
	// Offer is an entry just withdrawn that was in a digest already
	// emailed: the page offers its one-line correction notice (PRD 10.5
	// step 5). Older is an entry it had superseded, now current again.
	Offer, Older int64
	Captures     []captureRow
	Drafts       []entryRow
	Shared       []entryRow
}

// doneMessages are the notes My page shows after an action. The query only
// picks one by name and gives an entry id or a count, so no text from the
// URL reaches the page.
var doneMessages = map[string]string{
	"withdrawn":          "Entry #%d is withdrawn: its text is gone, it no longer appears in search, and the team's summaries, links, insights and stored digests no longer show it.",
	"already-gone":       "Entry #%d was already withdrawn.",
	"correction-queued":  "A one-line correction notice about entry #%d goes to the team within a minute.",
	"correction-already": "The correction notice about entry #%d was already sent or queued, so nothing changed.",
	"correction-none":    "Entry #%d is not a withdrawn entry from an emailed digest, so no notice was sent.",
	"shared":             "Entry #%d is shared with the team now.",
	"already":            "Entry #%d was not a draft, so nothing changed.",
	"shared-all":         "Drafts shared with the team now: %d.",
}

// me is My page (PRD 10.2 and 13): capture status, drafts with Share and
// Delete and "share all", and the person's recent shared entries. Only the
// person's own entries are read.
func (h *Handler) me(w http.ResponseWriter, r request) {
	ctx := r.Context()
	drafts, err := h.cfg.Store.OwnEntries(ctx, r.person.ID, store.StatusDraft, 100)
	if err != nil {
		h.fail(w, "load your entries", err)
		return
	}
	shared, err := h.cfg.Store.OwnEntries(ctx, r.person.ID, store.StatusShared, recentShared)
	if err != nil {
		h.fail(w, "load your entries", err)
		return
	}
	caps, err := h.cfg.Store.CaptureStatusOf(ctx, r.person.ID)
	if err != nil {
		h.fail(w, "load your capture status", err)
		return
	}
	q := r.URL.Query()
	d := meData{base: r.base("My page"), Msg: doneMessage(q.Get("done"), q.Get("n"))}
	if q.Get("done") == "withdrawn" || q.Get("done") == "already-gone" {
		// Ids only, so nothing from the URL but a number reaches the page;
		// the notice's own POST checks the entry again.
		if n, err := strconv.ParseInt(q.Get("n"), 10, 64); err == nil && n > 0 && q.Get("mailed") == "1" {
			d.Offer = n
		}
		if n, err := strconv.ParseInt(q.Get("older"), 10, 64); err == nil && n > 0 {
			d.Older = n
		}
	}
	for _, c := range caps {
		d.Captures = append(d.Captures, captureRow{Source: c.Source, Last: h.when(c.Last)})
	}
	d.Drafts = h.rows(drafts, false)
	d.Shared = h.rows(shared, true)
	render(w, http.StatusOK, "me", d)
}

func (h *Handler) rows(es []store.OwnEntry, shared bool) []entryRow {
	out := make([]entryRow, len(es))
	for i, e := range es {
		when := e.Created
		if shared {
			when = e.SharedAt
		}
		out[i] = entryRow{ID: e.ID, Kind: e.Kind, Evidence: e.Evidence, Title: e.Title, Body: e.Body, Detail: e.Detail,
			Source: e.Source, When: h.when(when), Proposed: e.Kind == "decision" && !e.Confirmed}
	}
	return out
}

func doneMessage(name, n string) string {
	f, ok := doneMessages[name]
	if !ok {
		return ""
	}
	v, err := strconv.ParseInt(n, 10, 64)
	if err != nil || v < 0 {
		return ""
	}
	return fmt.Sprintf(f, v)
}

func done(w http.ResponseWriter, r request, name string, n int64) {
	http.Redirect(w, r.Request, fmt.Sprintf("/?done=%s&n=%d", name, n), http.StatusSeeOther)
}

// entryID reads the {id} of /entries/{id}/....
func entryID(r request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

// withdraw withdraws one of the person's own entries (PRD 10.5 step 1, the
// same store call as delete_entry). Another person's entry answers like one
// that does not exist.
func (h *Handler) withdraw(w http.ResponseWriter, r request) {
	id, ok := entryID(r)
	if !ok {
		http.NotFound(w, r.Request)
		return
	}
	wd, err := h.cfg.Store.Withdraw(r.Context(), r.person.ID, id, "web")
	if errors.Is(err, store.ErrNotFound) {
		h.notYours(w, r, id)
		return
	}
	if err != nil {
		h.fail(w, "withdraw the entry", err)
		return
	}
	name := "withdrawn"
	if !wd.Changed {
		name = "already-gone"
	}
	url := fmt.Sprintf("/?done=%s&n=%d", name, id)
	if len(wd.EmailedDigests) > 0 {
		url += "&mailed=1"
	}
	if len(wd.Unsuperseded) > 0 {
		url += fmt.Sprintf("&older=%d", wd.Unsuperseded[0])
	}
	http.Redirect(w, r.Request, url, http.StatusSeeOther)
}

// correction queues the one-line correction notice for one of the person's
// own withdrawn entries that was in a digest already emailed (PRD 10.5 step
// 5), once: My page offers it after the withdrawal, and only the author's
// press sends it.
func (h *Handler) correction(w http.ResponseWriter, r request) {
	id, ok := entryID(r)
	if !ok {
		http.NotFound(w, r.Request)
		return
	}
	cn, err := h.cfg.Store.RequestCorrectionNotice(r.Context(), r.person.ID, id, "web")
	switch {
	case errors.Is(err, store.ErrNotFound):
		h.notYours(w, r, id)
	case errors.Is(err, store.ErrNotWithdrawn), errors.Is(err, store.ErrNotEmailed):
		done(w, r, "correction-none", id)
	case err != nil:
		h.fail(w, "queue the correction notice", err)
	case cn.Queued:
		done(w, r, "correction-queued", id)
	default:
		done(w, r, "correction-already", id)
	}
}

// shareDraft shares one of the person's drafts.
func (h *Handler) shareDraft(w http.ResponseWriter, r request) {
	id, ok := entryID(r)
	if !ok {
		http.NotFound(w, r.Request)
		return
	}
	changed, err := h.cfg.Store.ShareDraft(r.Context(), r.person.ID, id, "web")
	if errors.Is(err, store.ErrNotFound) {
		h.notYours(w, r, id)
		return
	}
	if err != nil {
		h.fail(w, "share the draft", err)
		return
	}
	if !changed {
		done(w, r, "already", id)
		return
	}
	done(w, r, "shared", id)
}

// shareAll shares every draft of the person ("share all", PRD 10.2).
func (h *Handler) shareAll(w http.ResponseWriter, r request) {
	n, err := h.cfg.Store.ShareAllDrafts(r.Context(), r.person.ID, "web")
	if err != nil {
		h.fail(w, "share your drafts", err)
		return
	}
	done(w, r, "shared-all", int64(n))
}

func (h *Handler) notYours(w http.ResponseWriter, r request, id int64) {
	h.messageFor(w, r, http.StatusNotFound, "Not found",
		fmt.Sprintf("Entry #%d is not one of your entries. Only your own entries can be changed. Nothing changed.", id))
}

// signOut revokes this browser's session.
func (h *Handler) signOut(w http.ResponseWriter, r request) {
	if err := h.cfg.Sessions.SignOut(w, r.Request); err != nil {
		h.fail(w, "sign you out", err)
		return
	}
	http.Redirect(w, r.Request, "/signin", http.StatusSeeOther)
}

// flow is one row of PRD 10.4's table.
type flow struct{ Data, To string }

// flows is PRD 10.4, "What is sent where", which the PRD says the About page
// shows. A test holds it to the PRD.
var flows = []flow{
	{"Coding-session transcript (redacted)", "The model provider used by summarizer_cmd on that Mac. Not to the Nōmiso server"},
	{"Pasted chat text", "The Nōmiso server, then the Claude API for extraction. Deleted from the server after extraction or after 24 hours"},
	{"Shared entries", "The Claude API during place, refresh, review and digest jobs"},
	{"Drafts", "Stored on the server. Not sent to any LLM"},
	{"Digests and briefs", "Resend, which delivers them by email"},
	{"Sign-in emails (address, link and code)", "Resend"},
	{"The whole database, drafts included", "Cloudflare R2, as the Litestream backup (section 11.5)"},
}

// about is public: what Nōmiso stores, who sees what, and how to withdraw.
func (h *Handler) about(w http.ResponseWriter, r *http.Request) {
	b := base{Title: "About", Org: h.cfg.Org, Zone: org.ZoneLabel(h.cfg.Zone)}
	if p, ok := h.cfg.Sessions.SessionPerson(r); ok {
		b = request{Request: r, person: p, csrf: csrfToken(r), org: h.cfg.Org, zone: h.cfg.Zone}.base("About")
	}
	mode := h.cfg.CaptureMode
	if mode == "" {
		mode = "ask"
	}
	render(w, http.StatusOK, "about", struct {
		base
		Mode  string
		Flows []flow
	}{b, mode, flows})
}
