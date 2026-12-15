package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/tushardhara/nomiso/internal/entrycheck"
	"github.com/tushardhara/nomiso/internal/extract"
	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/redact"
	"github.com/tushardhara/nomiso/internal/store"
)

// The paste box (route B; PRD sections 5, 10 and 13). The order on Extract:
//
//  1. Is extraction available? If not, say so; nothing is stored.
//  2. Size and credentials: a chat over MaxPasteBytes, or with anything
//     shaped like a key or password, is refused before it is stored or
//     sent, and is not echoed back.
//  3. Store it (store.CreatePaste: consent 'none', raw text kept).
//  4. Extract, inline, within ExtractTimeout, through the token caps when
//     nomisod set them: a call past a cap is refused before it is sent.
//  5. Clear the raw text, whatever happened, with a context the request's
//     end cannot cancel. If extraction failed or found nothing, delete the
//     capture row too.
//  6. Show the preview: each item editable, none ticked. The items live
//     only in the page; nothing is an entry yet.
//
// On Share, the ticked items are checked again in full (entrycheck: values,
// lengths, credentials), because the form is the person's to edit, and are
// stored by store.SharePaste.

type pasteData struct {
	base
	Msg       string
	Available bool
	MaxKB     int
}

func (h *Handler) available() bool {
	m := h.cfg.LLM
	// nomisod puts the token caps in front of whatever LLM it chose; the
	// model behind them decides whether extraction can run at all.
	if c, ok := m.(*llm.Capped); ok && c != nil {
		m = c.Next
	}
	if m == nil {
		return false
	}
	_, off := m.(llm.Disabled)
	return !off
}

func (h *Handler) pasteForm(w http.ResponseWriter, r request) {
	h.renderPaste(w, r, http.StatusOK, "")
}

// notDone is the status of a page that says extraction is not available,
// failed or took too long. Not a 5xx: Cloudflare, in front of the server,
// replaces an origin's 502 or 504 with its own branded page ("Cloudflare
// returns a Cloudflare-branded HTTP 502 or 504 error",
// https://developers.cloudflare.com/support/troubleshooting/http-status-codes/cloudflare-5xx-errors/error-502-504/,
// checked 10 Dec 2026), and its 503 page does not say either way, so the
// person would never read the message. The page is the paste form again,
// with the message, as for any other refused form.
const notDone = http.StatusOK

func (h *Handler) renderPaste(w http.ResponseWriter, r request, status int, msg string) {
	render(w, status, "paste", pasteData{base: r.base("Paste a chat"), Msg: msg, Available: h.available(), MaxKB: MaxPasteBytes / 1000})
}

func (h *Handler) paste(w http.ResponseWriter, r request) {
	if !h.available() {
		h.renderPaste(w, r, notDone, "")
		return
	}
	chat := extract.Normalize(r.PostForm.Get("chat"))
	switch {
	case chat == "":
		h.renderPaste(w, r, http.StatusBadRequest, "Paste a chat first.")
		return
	case len(chat) > MaxPasteBytes:
		h.renderPaste(w, r, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("That chat is %d KB; the paste box takes at most %d KB. Paste the part worth sharing. Nothing was stored.", len(chat)/1000, MaxPasteBytes/1000))
		return
	}
	if found := credentialLines(chat); found != "" {
		h.renderPaste(w, r, http.StatusUnprocessableEntity,
			"Nothing was stored or sent: the chat looks like it contains a credential ("+found+"). Remove it and paste again.")
		return
	}

	id, err := h.cfg.Store.CreatePaste(r.Context(), r.person.ID, chat, "web-paste:"+randomHex())
	if err != nil {
		h.fail(w, "store the chat", err)
		return
	}
	// The text goes whatever happens, even if the model call panics; the
	// clean-up writes use a context the request's end cannot cancel.
	cleared := false
	defer func() {
		if !cleared {
			h.clearRawText(r, id)
		}
	}()
	ctx, cancel := context.WithTimeout(r.Context(), h.cfg.ExtractTimeout)
	items, runErr := extract.Run(ctx, h.cfg.LLM, chat, h.cfg.Org)
	cancel()
	h.clearRawText(r, id)
	cleared = true
	if runErr != nil || len(items) == 0 {
		h.discard(r, id)
	}
	if runErr != nil {
		// llm errors never quote the chat or the answer.
		h.cfg.Logf("web: extraction for capture %d failed: %v", id, runErr)
		h.renderPaste(w, r, notDone, extractFailure(runErr)+" The pasted text was deleted and nothing was stored.")
		return
	}
	if len(items) == 0 {
		h.messageFor(w, r, http.StatusOK, "Nothing to share",
			"Nothing in that chat looked worth sharing with the team. The pasted text was deleted and nothing was stored.")
		return
	}
	pv := make([]previewItem, len(items))
	for i, it := range items {
		pv[i] = previewItem{Index: i, Kind: it.Kind, Evidence: it.Evidence, Title: it.Title, Body: it.Body, Detail: it.Detail}
		// Say up front what Share would refuse, such as a long title.
		if _, err := entrycheck.Check(pv[i].entry()); err != nil {
			pv[i].Problem = "Fix before sharing: " + err.Error() + "."
		}
	}
	h.renderPreview(w, r, http.StatusOK, id, pv, "")
}

// credentialLines names the kinds of credential found in text and the lines
// they are on, never the text itself. "" if there are none.
func credentialLines(text string) string {
	fs := redact.Find(text)
	if len(fs) == 0 {
		return ""
	}
	var parts []string
	seen := map[string]bool{}
	for _, f := range fs {
		line := strings.Count(text[:f.Start], "\n") + 1
		p := fmt.Sprintf("%s on line %d", f.Kind, line)
		if !seen[p] {
			seen[p] = true
			parts = append(parts, p)
		}
		if len(parts) == 5 {
			break
		}
	}
	return strings.Join(parts, ", ")
}

func extractFailure(err error) string {
	switch {
	case errors.Is(err, llm.ErrCapReached):
		// Refused before anything was sent (PRD 7.3). The cap resets at
		// midnight in the team's zone.
		return "The language model's daily limit has been reached, so extraction is off for today. Try again tomorrow."
	case errors.Is(err, llm.ErrNotConfigured), errors.Is(err, llm.ErrNoModel):
		return "Extraction is not available on this server: no language model is configured for it."
	case errors.Is(err, context.DeadlineExceeded):
		return "Extraction took too long. Try again, or paste a shorter part of the chat."
	case errors.Is(err, llm.ErrBadOutput):
		return "The language model's answer could not be used. Try again."
	}
	return "Extraction failed. Try again in a minute."
}

func (h *Handler) clearRawText(r request, id int64) {
	ctx, cancel := detached(r.Request)
	defer cancel()
	if err := h.cfg.Store.ClearRawText(ctx, id); err != nil {
		// Retention clears it within a day (PRD 10.6).
		h.cfg.Logf("web: %v", err)
	}
}

func (h *Handler) discard(r request, id int64) {
	ctx, cancel := detached(r.Request)
	defer cancel()
	if err := h.cfg.Store.DeletePaste(ctx, r.person.ID, id); err != nil {
		h.cfg.Logf("web: discard capture %d: %v", id, err)
	}
}

// previewItem is one proposed entry in the preview form.
type previewItem struct {
	Index                               int
	Kind, Evidence, Title, Body, Detail string
	Picked                              bool
	Problem                             string
}

func (p previewItem) entry() store.NewEntry {
	return store.NewEntry{Kind: p.Kind, Evidence: p.Evidence, Title: p.Title, Body: p.Body, Detail: p.Detail}
}

type previewData struct {
	base
	Msg                          string
	CaptureID                    int64
	Items                        []previewItem
	Kinds, Evidences             []string
	MaxTitle, MaxBody, MaxDetail int
}

func (h *Handler) renderPreview(w http.ResponseWriter, r request, status int, captureID int64, items []previewItem, msg string) {
	render(w, status, "preview", previewData{base: r.base("Proposed entries"), Msg: msg, CaptureID: captureID, Items: items,
		Kinds: entrycheck.Kinds, Evidences: entrycheck.Evidences,
		MaxTitle: entrycheck.MaxTitle, MaxBody: entrycheck.MaxBody, MaxDetail: entrycheck.MaxDetail})
}

// share stores the ticked items of a preview.
func (h *Handler) share(w http.ResponseWriter, r request) {
	captureID, err := strconv.ParseInt(r.PostForm.Get("capture"), 10, 64)
	if err != nil || captureID <= 0 {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	picked := map[int]bool{}
	for _, v := range r.PostForm["pick"] {
		if i, err := strconv.Atoi(v); err == nil {
			picked[i] = true
		}
	}
	// The preview has at most MaxPerCapture items, numbered from 0; fields
	// beyond that are ignored.
	var items []previewItem
	for i := range entrycheck.MaxPerCapture {
		key := strconv.Itoa(i)
		if _, ok := r.PostForm["title_"+key]; !ok {
			continue
		}
		items = append(items, previewItem{Index: i, Picked: picked[i],
			Kind: r.PostForm.Get("kind_" + key), Evidence: r.PostForm.Get("evidence_" + key),
			Title:  r.PostForm.Get("title_" + key),
			Body:   extract.Normalize(r.PostForm.Get("body_" + key)),
			Detail: extract.Normalize(r.PostForm.Get("detail_" + key))})
	}
	var entries []store.NewEntry
	bad := false
	for i := range items {
		if !items[i].Picked {
			continue
		}
		e, err := entrycheck.Check(items[i].entry())
		if err != nil {
			items[i].Problem = "Not shared: " + err.Error() + "."
			bad = true
			continue
		}
		entries = append(entries, e)
	}
	switch {
	case bad:
		h.renderPreview(w, r, http.StatusUnprocessableEntity, captureID, items, "Nothing was shared yet. Fix the items marked below, or untick them, and press Share again.")
		return
	case len(entries) == 0:
		h.renderPreview(w, r, http.StatusUnprocessableEntity, captureID, items, "No item was ticked, so nothing was shared. Tick the items to share, or leave this page to share nothing.")
		return
	}
	res, err := h.cfg.Store.SharePaste(r.Context(), r.person.ID, captureID, entries)
	if errors.Is(err, store.ErrNotFound) {
		h.messageFor(w, r, http.StatusNotFound, "Not found", "That paste is not one of yours, or it no longer exists. Nothing was shared.")
		return
	}
	if err != nil {
		h.fail(w, "share the items", err)
		return
	}
	title := fmt.Sprintf("Shared %d items", len(res.Entries))
	if res.Repeated {
		title = "Already shared"
	}
	render(w, http.StatusOK, "shared", struct {
		base
		Repeated bool
		Entries  []store.SavedEntry
	}{r.base(title), res.Repeated, res.Entries})
}

// randomHex is a 128-bit random idempotency key for a paste: each paste is
// its own capture.
func randomHex() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand: %v", err))
	}
	return hex.EncodeToString(b)
}
