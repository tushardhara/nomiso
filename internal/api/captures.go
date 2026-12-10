package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/tushardhara/nomiso/internal/entrycheck"
	"github.com/tushardhara/nomiso/internal/oauth"
	"github.com/tushardhara/nomiso/internal/store"
)

// maxCaptureBytes bounds one request: ten entries at their maximum length,
// in the widest UTF-8, fit with room to spare.
const maxCaptureBytes = 1 << 20

// Idempotency keys the CLI sends: SHA-256 hex in practice (PRD 11.3), so
// any key of 16 to 128 characters from a safe alphabet is accepted.
const (
	minKey = 16
	maxKey = 128
)

// Sources the REST API accepts (captures.source). Chat routes come through
// /mcp or the paste box, never here.
var restSources = []string{"claude-code", "codex", "cli"}

// CaptureRequest is the POST /api/captures body. It has no author, consent
// or person: the author is always the token's person, and an "author"
// field, like any other unknown field, is ignored.
type CaptureRequest struct {
	// Source is claude-code or codex for a repo hook's capture, cli for an
	// entry typed at the command line.
	Source string `json:"source"`
	// SourceRef names where it came from: for a hook capture, the repo and
	// the session id.
	SourceRef string `json:"source_ref,omitempty"`
	// ConversationKey groups one session's captures, so an entry whose kind
	// and title match one already saved from the session is reported as a
	// duplicate, not stored again.
	ConversationKey string `json:"conversation_key,omitempty"`
	// Share is "now" (the default) or "draft". A repo opted in with
	// `nomiso hook install --review` sends "draft" (PRD 10.1).
	Share string `json:"share,omitempty"`
	// IdempotencyKey identifies the batch (PRD 11.3: SHA-256 of source,
	// session id, start and end offset). A repeat returns the first result.
	IdempotencyKey string       `json:"idempotency_key"`
	Entries        []EntryInput `json:"entries"`
}

// EntryInput is one entry, with the fields sync_research takes. ThreadHint
// (optional) goes with the entry's job place when it is shared; it is
// checked for credentials and never stored on the entry.
type EntryInput struct {
	Kind       string `json:"kind"`
	Evidence   string `json:"evidence"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Detail     string `json:"detail,omitempty"`
	ThreadHint string `json:"thread_hint,omitempty"`
}

// CaptureResponse is what POST /api/captures returns: 201 when stored, 200
// for a repeated idempotency key.
type CaptureResponse struct {
	CaptureID int64          `json:"capture_id"`
	Author    string         `json:"author"`
	Repeated  bool           `json:"repeated"`
	Entries   []CapturedItem `json:"entries"`
}

// CapturedItem is one submitted entry's outcome, in the order sent.
type CapturedItem struct {
	ID     int64  `json:"id"`
	Status string `json:"status"` // shared, draft, withdrawn or deleted
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	// Duplicate: it matched an entry already saved under the same
	// conversation key, whose id this is; nothing new was stored for it.
	Duplicate bool `json:"duplicate"`
	// Withdrawn: the entry is withdrawn (its title is then empty). An entry
	// sent again after it was withdrawn from the same session is reported
	// here and never saved again: withdrawn stays withdrawn.
	Withdrawn bool `json:"withdrawn"`
	// SharedNow: it matched the person's own draft from the same session,
	// and this request, which shares now, shared that draft.
	SharedNow bool `json:"shared_now,omitempty"`
}

// captures stores one batch of entries for the token's person, with the
// same rules as sync_research (entrycheck). Consent follows PRD 10.1: a
// hook capture (claude-code, codex) has standing consent, given by
// installing the hook in that repo, and is shared at once, visible to the
// whole team (decided 10 Dec 2026: nothing is private within the team); an
// entry typed at the CLI is explicit; "draft" (a repo installed with
// --review) has none and stays the author's draft. Through SaveCapture, as
// for every way of sharing, each entry shared here queues job place.
func (a *api) captures(w http.ResponseWriter, r *http.Request) {
	g, ok := oauth.GrantFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "sign in required")
		return
	}
	// 403, not 401: a 401 makes the CLI refresh and retry, which cannot add
	// a scope (RFC 6750 section 3.1).
	if !g.CanWrite() {
		w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="read write"`)
		writeError(w, http.StatusForbidden, "this sign-in has read access only; run `nomiso login` again to allow write")
		return
	}
	if a.cfg.Store == nil {
		writeError(w, http.StatusServiceUnavailable, "captures are not available on this server")
		return
	}
	var req CaptureRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCaptureBytes))
	if err := dec.Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the request is larger than %d bytes", maxCaptureBytes))
			return
		}
		writeError(w, http.StatusBadRequest, "the body must be one JSON object")
		return
	}
	nc, err := newCapture(g, req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := a.cfg.Store.SaveCapture(r.Context(), nc)
	if errors.Is(err, store.ErrKeyInUse) {
		writeError(w, http.StatusConflict, "idempotency_key is already used by another request; send a new key")
		return
	}
	if err != nil {
		a.cfg.Logf("api: save capture: %v", err)
		writeError(w, http.StatusInternalServerError, "could not save just now; try again later")
		return
	}
	out := CaptureResponse{CaptureID: res.CaptureID, Author: g.Person.Name, Repeated: res.Repeated,
		Entries: make([]CapturedItem, 0, len(res.Entries))}
	for _, e := range res.Entries {
		out.Entries = append(out.Entries, CapturedItem{ID: e.ID, Status: e.Status, Kind: e.Kind, Title: e.Title, Duplicate: e.Duplicate,
			Withdrawn: e.Status == store.StatusWithdrawn, SharedNow: e.SharedNow})
	}
	status := http.StatusCreated
	if res.Repeated {
		status = http.StatusOK
	}
	writeJSON(w, status, out)
}

// newCapture checks a request and turns it into the store's capture.
func newCapture(g oauth.Grant, req CaptureRequest) (store.NewCapture, error) {
	source := strings.TrimSpace(req.Source)
	if !slices.Contains(restSources, source) {
		return store.NewCapture{}, fmt.Errorf("source must be one of %s; nothing was saved", strings.Join(restSources, ", "))
	}
	var share bool
	switch strings.TrimSpace(req.Share) {
	case "", "now":
		share = true
	case "draft":
	default:
		return store.NewCapture{}, errors.New(`share must be "now" or "draft"; nothing was saved`)
	}
	consent := store.ConsentNone
	if share {
		consent = store.ConsentStanding
		if source == "cli" {
			consent = store.ConsentExplicit
		}
	}
	key := strings.TrimSpace(req.IdempotencyKey)
	if len(key) < minKey || len(key) > maxKey || strings.IndexFunc(key, notKeyChar) >= 0 {
		return store.NewCapture{}, fmt.Errorf("idempotency_key must be %d to %d characters of letters, digits, '.', '_', ':' or '-'; nothing was saved", minKey, maxKey)
	}
	in := make([]store.NewEntry, len(req.Entries))
	for i, e := range req.Entries {
		in[i] = store.NewEntry{Kind: e.Kind, Evidence: e.Evidence, Title: e.Title, Body: e.Body, Detail: e.Detail,
			ThreadHint: e.ThreadHint}
	}
	entries, err := entrycheck.CheckAll(in)
	if err != nil {
		return store.NewCapture{}, err
	}
	sourceRef := entrycheck.SourceRef(req.SourceRef)
	convKey, err := entrycheck.ConversationKey(req.ConversationKey)
	if err != nil {
		return store.NewCapture{}, err
	}
	for _, f := range []struct{ name, v string }{{"source_ref", sourceRef}, {"conversation_key", convKey}} {
		if err := entrycheck.Credentials(f.name, f.v); err != nil {
			return store.NewCapture{}, err
		}
	}
	return store.NewCapture{
		PersonID: g.Person.ID, Via: "cli", Source: source, SourceRef: sourceRef, Consent: consent, Share: share,
		IdempotencyKey: storedKey(g.Person.ID, key), ConversationKey: convKey, Entries: entries,
		DedupeKey: entrycheck.DedupeKey,
	}, nil
}

// storedKey is the key kept in captures.idempotency_key: the client's key
// hashed with the person, under its own prefix, so it can never meet a key
// from /mcp or another person's client (which would answer "already used"
// and tell one person about another's request).
func storedKey(personID int64, key string) string {
	sum := sha256.Sum256([]byte(strconv.FormatInt(personID, 10) + "\x00" + key))
	return "rest:" + hex.EncodeToString(sum[:])
}

func notKeyChar(r rune) bool {
	return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == ':' || r == '-')
}
