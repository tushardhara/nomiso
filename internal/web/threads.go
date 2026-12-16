package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/tushardhara/nomiso/internal/store"
)

type threadRow struct {
	ID                                     int64
	Title, State, Contributors, LastActive string
	Entries                                int
	Stale                                  bool
}

// threads is the list of research threads (PRD 13): each with what the
// reader may see of it, most recently active first.
func (h *Handler) threads(w http.ResponseWriter, r request) {
	ts, err := h.cfg.Store.Threads(r.Context(), store.ThreadQuery{ReaderID: r.person.ID})
	if err != nil {
		h.fail(w, "load the threads", err)
		return
	}
	rows := make([]threadRow, len(ts))
	for i, t := range ts {
		rows[i] = threadRow{ID: t.ID, Title: t.Title, State: t.State, Contributors: strings.Join(t.Contributors, ", "),
			LastActive: h.when(t.LastActivity), Entries: t.Entries, Stale: t.Stale}
	}
	var behind []string
	now := h.cfg.Now()
	if b, err := h.cfg.Store.PlacementBacklog(r.Context(), now); err != nil {
		h.cfg.Logf("web: placement backlog: %v", err)
	} else {
		if b.Waiting > 0 && now.Sub(b.OldestWaiting) > store.PlacementBehind {
			behind = append(behind, fmt.Sprintf("Filing is behind: %d shared %s waiting for a thread, the oldest since %s. "+
				"Waiting entries are searchable now and are filed when Nōmiso can.", b.Waiting, entries(b.Waiting),
				b.OldestWaiting.In(h.cfg.Zone).Format("2 Jan 2006 15:04")))
		}
		if b.Unfiled > 0 {
			behind = append(behind, fmt.Sprintf("%d shared %s in no thread because filing failed or no AI model is configured. "+
				"They are searchable. An admin can file them with nomisod admin place --all once a model works.", b.Unfiled, entries(b.Unfiled)))
		}
	}
	render(w, http.StatusOK, "threads", struct {
		base
		Threads []threadRow
		Behind  []string
	}{r.base("Threads"), rows, behind})
}

func entries(n int) string {
	if n == 1 {
		return "entry is"
	}
	return "entries are"
}

type threadEntryRow struct {
	ID                                                int64
	Author, Kind, Evidence, Title, Body, Detail, When string
	Proposed                                          bool // an unconfirmed decision
	Draft, Resolved                                   bool
	SupersededBy                                      int64
}

type threadLinkRow struct {
	ID, From, To                               int64
	FromTitle, ToTitle, Relation, Origin, Note string
	Proposed                                   bool
	// An end outside this thread links to its own thread (0: none).
	FromElsewhere, ToElsewhere bool
	FromThread, ToThread       int64
}

// relationText words a link's relation between its two titles. A proposal
// is worded as inference, "may contradict" (PRD 7.3: "Inferred statements
// are worded as inference").
func relationText(relation string, proposed bool) string {
	verb, ok := map[string]string{store.RelSupports: "support", store.RelContradicts: "contradict",
		store.RelDuplicates: "duplicate", store.RelSupersedes: "supersede", store.RelRelated: "be related to"}[relation]
	switch {
	case !ok:
		return relation
	case proposed:
		return "may " + verb
	case relation == store.RelRelated:
		return "is related to"
	}
	return relation
}

type threadPage struct {
	base
	Msg                                      string
	ID                                       int64
	Objective, State, Understanding, Updated string
	Contributors                             string
	Stale                                    bool
	Revisions                                []string
	Entries                                  []threadEntryRow
	Links                                    []threadLinkRow
}

// threadMessages are the notes the thread page shows after a link action,
// picked by name, with the link id; nothing else from the URL reaches the
// page.
var threadMessages = map[string]string{
	"link-confirmed": "Link #%d is confirmed.",
	"link-dismissed": "Link #%d is dismissed. It will not be proposed again.",
	"link-already":   "Link #%d was already like that, so nothing changed.",
	"link-final":     "Link #%d is no longer a proposal, so it cannot be confirmed or dismissed here. Nothing changed.",
}

// thread is one thread's page (PRD 13): objective, state, contributors,
// understanding, entries in time order, links and revision dates. It shows
// the same view get_thread returns (store.ViewThread), whole, with Confirm
// and Dismiss on each proposed link.
func (h *Handler) thread(w http.ResponseWriter, r request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		h.noThread(w, r)
		return
	}
	v, err := h.cfg.Store.ViewThread(r.Context(), r.person.ID, id)
	if errors.Is(err, store.ErrNotFound) {
		h.noThread(w, r)
		return
	}
	if err != nil {
		h.fail(w, "load the thread", err)
		return
	}
	p := threadPage{base: r.base(v.Title), ID: v.ID, Objective: v.Objective, State: v.State, Understanding: v.Understanding,
		Updated: h.when(v.LastActivity), Contributors: strings.Join(v.Contributors, ", "), Stale: v.Stale}
	if f, ok := threadMessages[r.URL.Query().Get("done")]; ok {
		if n, err := strconv.ParseInt(r.URL.Query().Get("n"), 10, 64); err == nil && n > 0 {
			p.Msg = fmt.Sprintf(f, n)
		}
	}
	for _, rev := range v.Revisions {
		p.Revisions = append(p.Revisions, h.when(rev))
	}
	for _, e := range v.Entries {
		p.Entries = append(p.Entries, threadEntryRow{ID: e.ID, Author: e.Author, Kind: e.Kind, Evidence: e.Evidence, Title: e.Title,
			Body: e.Body, Detail: e.Detail, When: h.when(e.Date), Proposed: e.Kind == "decision" && !e.Confirmed,
			Draft: e.Status == store.StatusDraft, Resolved: e.Resolved, SupersededBy: e.SupersededBy})
	}
	for _, l := range v.Links {
		p.Links = append(p.Links, threadLinkRow{ID: l.ID, From: l.From, To: l.To, FromTitle: l.FromTitle, ToTitle: l.ToTitle,
			Relation: relationText(l.Relation, l.State == store.LinkProposed), Origin: l.Origin, Note: l.Note, Proposed: l.State == store.LinkProposed,
			FromElsewhere: l.FromThread != v.ID, ToElsewhere: l.ToThread != v.ID, FromThread: l.FromThread, ToThread: l.ToThread})
	}
	render(w, http.StatusOK, "thread", p)
}

func (h *Handler) noThread(w http.ResponseWriter, r request) {
	h.messageFor(w, r, http.StatusNotFound, "Not found", "There is no such research thread. See the list of threads.")
}

// setLink confirms or dismisses a proposed link from the thread page. Any
// team member may (PRD 7.3; everything shared is visible to all, 10.1), but
// only a link whose two entries they can see (store.DecideProposal); any
// other answers like a link that does not exist. A link that is not a
// proposal any more (confirmed, or dismissed) does not change. The form's
// thread field, or back=team, only says which page to return to.
func (h *Handler) setLink(state string) handlerFunc {
	return func(w http.ResponseWriter, r request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			http.NotFound(w, r.Request)
			return
		}
		changed, err := h.cfg.Store.DecideProposal(r.Context(), store.Actor{PersonID: r.person.ID, Via: "web"}, id, state)
		done := "link-" + state
		switch {
		case errors.Is(err, store.ErrNotFound):
			h.messageFor(w, r, http.StatusNotFound, "Not found", fmt.Sprintf("Link #%d does not exist. Nothing changed.", id))
			return
		case errors.Is(err, store.ErrTransition):
			done = "link-final"
		case err != nil:
			h.fail(w, "change the link", err)
			return
		case !changed:
			done = "link-already"
		}
		back := backTo(r, "/threads")
		if t, err := strconv.ParseInt(r.PostForm.Get("thread"), 10, 64); err == nil && t > 0 {
			back = fmt.Sprintf("/threads/%d", t)
		}
		http.Redirect(w, r.Request, fmt.Sprintf("%s?done=%s&n=%d", back, done, id), http.StatusSeeOther)
	}
}
