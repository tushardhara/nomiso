package oauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/tushardhara/nomiso/internal/signin"
	"github.com/tushardhara/nomiso/internal/store"
)

const (
	maxStateLen  = 1024
	maxRawLen    = 8 << 10
	maxNameRunes = 40
	fetchTimeout = 10 * time.Second
)

// S256 challenges are base64url SHA-256 digests: exactly 43 characters.
var challengeRE = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// authRequest is a validated authorization request. Serialised as JSON, it
// is the signin.Request Raw that the sign-in pages carry in a hidden form
// field and hand back to Complete, so it is untrusted when it returns.
type authRequest struct {
	ResponseType string `json:"response_type"`
	ClientID     string `json:"client_id"`
	RedirectURI  string `json:"redirect_uri"`
	State        string `json:"state,omitempty"`
	Challenge    string `json:"code_challenge"`
	Method       string `json:"code_challenge_method"`
	Scope        string `json:"scope"`
	Resource     string `json:"resource"`
}

// authError is a failed authorization request. A redirect error goes back
// to the client's callback with iss; a page error is shown in the browser,
// because the client or its redirect URI is not trusted.
type authError struct {
	redirect bool
	code     string
	desc     string
}

func pageError(code, desc string) *authError { return &authError{code: code, desc: desc} }
func redirectError(code, desc string) *authError {
	return &authError{redirect: true, code: code, desc: desc}
}

// client is a resolved OAuth client.
type client struct {
	id           string
	name         string // self-asserted: shown only next to a verified host
	redirectURIs []string
	cimd         bool
	host         string // CIMD: the client_id URL's host
}

// display is what the sign-in page names as the app asking for access. The
// MCP spec says the server "MUST clearly display the redirect URI hostname"
// and Claude's docs say to name the client_id host, since client_name is
// self-asserted (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/M1-notes.md section 1). So the verified hosts always
// appear: for a CIMD client both, labelled, as in
// "ChatGPT (client: chatgpt.com, returns to: chatgpt.com)"; for a DCR
// client the redirect host, which is all that was verified.
func (c client) display(redirectURI string) string {
	loopback := isLoopbackRedirect(redirectURI)
	var where []string
	switch {
	case c.cimd:
		returnsTo := "an app on this computer"
		if !loopback {
			if u, err := url.Parse(redirectURI); err == nil {
				returnsTo = u.Hostname()
			}
		}
		where = append(where, "client: "+c.host, "returns to: "+returnsTo)
	case loopback:
		where = append(where, "returning to an app on this computer")
	default:
		if u, err := url.Parse(redirectURI); err == nil {
			where = append(where, u.Hostname())
		}
	}
	name := cleanName(c.name)
	if name == "" {
		return strings.Join(where, ", ")
	}
	return name + " (" + strings.Join(where, ", ") + ")"
}

// cleanName drops invisible characters, turns control characters and runs of
// space into one space, and caps the length. A client chooses its own name,
// and the page must show what it says, not text that hides or reorders
// itself (U+202E would make the hosts after it read backwards).
func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if invisible(r) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); len(r) > maxNameRunes {
		s = string(r[:maxNameRunes]) + "…"
	}
	return s
}

// invisible reports whether r shows nothing by itself: format characters
// (unicode.Cf: bidi controls such as U+202E, zero-width U+200B to U+200D,
// U+FEFF, tag characters), private-use and unassigned code points, and the
// default-ignorable letters and selectors that render blank (Hangul fillers
// such as U+3164, variation selectors). Space and control characters are
// not: cleanName turns them into separators.
func invisible(r rune) bool {
	if unicode.IsSpace(r) || unicode.IsControl(r) {
		return false
	}
	return !unicode.IsGraphic(r) || unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

// Whether resolveClient may fetch a CIMD document that is not cached.
const (
	cacheOnly = false
	mayFetch  = true
)

// resolveClient finds a client: a CIMD document (cached, else fetched if
// fetch is set), or a DCR registration. A client_id whose fetch failed less
// than cimdRetryAfter ago is refused without fetching again.
func (s *Server) resolveClient(ctx context.Context, id string, fetch bool) (client, error) {
	if !IsCIMDClientID(id) {
		c, err := s.store.OAuthClientByID(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return client{}, errors.New("unknown client_id")
		}
		if err != nil {
			return client{}, err
		}
		return client{id: c.ID, name: c.Name, redirectURIs: c.RedirectURIs}, nil
	}
	u, err := ParseCIMDURL(id)
	if err != nil {
		return client{}, err
	}
	now := s.now()
	meta, ok := s.clients.get(id, now)
	if !ok {
		switch {
		case !fetch:
			return client{}, errors.New("metadata document not cached, and not fetched here")
		case s.failed.recent(id, now):
			return client{}, errors.New("metadata document failed moments ago; not fetched again yet")
		}
		fctx, cancel := context.WithTimeout(ctx, fetchTimeout)
		defer cancel()
		var ttl time.Duration
		if meta, ttl, err = s.fetcher.Fetch(fctx, id); err != nil {
			// A request that ended (the browser went away) says nothing
			// about the document, so it does not hold back the next try.
			if ctx.Err() == nil {
				s.failed.add(id, now)
			}
			return client{}, err
		}
		s.clients.put(id, meta, now.Add(ttl), now)
	}
	// Only allowlisted URIs count. A document may list others; they are
	// ignored rather than failing the whole client.
	var uris []string
	for _, r := range meta.RedirectURIs {
		if AllowedRedirect(r) {
			uris = append(uris, r)
		}
	}
	if len(uris) == 0 {
		return client{}, errors.New("the client's metadata lists no redirect URI this server accepts")
	}
	return client{id: id, name: meta.ClientName, redirectURIs: uris, cimd: true, host: u.Hostname()}, nil
}

// check validates an authorization request in place: first the client and
// redirect URI, whose failures must not redirect, then the rest. It fills
// in the default redirect URI, resource and scope. fetch is passed on to
// resolveClient.
func (s *Server) check(ctx context.Context, ar *authRequest, repeated string, fetch bool) (client, *authError) {
	switch {
	case repeated == "client_id" || repeated == "redirect_uri":
		return client{}, pageError("invalid_request", repeated+" is repeated")
	case ar.ClientID == "":
		return client{}, pageError("invalid_request", "client_id is missing")
	}
	c, err := s.resolveClient(ctx, ar.ClientID, fetch)
	if err != nil {
		// The reason goes to the log only: echoing fetch errors (refused,
		// timed out, address not allowed) would make the page a probe of
		// what the server can reach.
		s.logf("oauth: client %q refused: %v", ar.ClientID, err)
		return client{}, pageError("invalid_client", "this app is not recognised")
	}
	if ar.RedirectURI == "" && len(c.redirectURIs) == 1 {
		ar.RedirectURI = c.redirectURIs[0]
	}
	if !AllowedRedirect(ar.RedirectURI) || !redirectRegistered(c.redirectURIs, ar.RedirectURI) {
		return c, pageError("invalid_request", "the app asked to return to an address this server does not allow")
	}
	switch {
	case repeated != "":
		return c, redirectError("invalid_request", repeated+" is repeated")
	case ar.ResponseType != "code":
		return c, redirectError("unsupported_response_type", "response_type must be code")
	case ar.Method != "S256":
		return c, redirectError("invalid_request", "code_challenge_method must be S256")
	case !challengeRE.MatchString(ar.Challenge):
		return c, redirectError("invalid_request", "code_challenge must be an S256 challenge")
	case len(ar.State) > maxStateLen:
		return c, redirectError("invalid_request", "state is too long")
	}
	// RFC 8707. MCP clients always send it; a missing one means this
	// server's only resource.
	if ar.Resource == "" {
		ar.Resource = s.resource
	}
	if ar.Resource != s.resource {
		return c, redirectError("invalid_target", "resource must be "+s.resource)
	}
	ar.Scope = normalizeScope(ar.Scope)
	return c, nil
}

// normalizeScope keeps the known scopes, sorted, and grants "read write"
// when neither was asked for.
func normalizeScope(scope string) string {
	set := map[string]bool{}
	for _, f := range strings.Fields(scope) {
		for _, ok := range serverScopes {
			if f == ok {
				set[f] = true
			}
		}
	}
	if !set["read"] && !set["write"] {
		set["read"], set["write"] = true, true
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func fromQuery(v url.Values) (authRequest, string) {
	repeated := ""
	for _, k := range []string{"client_id", "redirect_uri", "response_type", "state", "code_challenge", "code_challenge_method", "scope", "resource"} {
		if len(v[k]) > 1 && (repeated == "" || k == "client_id" || k == "redirect_uri") {
			repeated = k
		}
	}
	return authRequest{
		ResponseType: v.Get("response_type"),
		ClientID:     v.Get("client_id"),
		RedirectURI:  v.Get("redirect_uri"),
		State:        v.Get("state"),
		Challenge:    v.Get("code_challenge"),
		Method:       v.Get("code_challenge_method"),
		Scope:        v.Get("scope"),
		Resource:     v.Get("resource"),
	}, repeated
}

func decodeRaw(raw string) (authRequest, error) {
	var ar authRequest
	if len(raw) > maxRawLen {
		return ar, errors.New("request too large")
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ar); err != nil {
		return authRequest{}, err
	}
	if dec.More() {
		return authRequest{}, errors.New("trailing data")
	}
	return ar, nil
}

// authorize is the authorization endpoint. A valid request goes on to the
// email sign-in; everything about the request travels with it.
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	if ok, retry := s.limitIP(s.authorizeIP, r, s.now()); !ok {
		// A page, not a temporarily_unavailable redirect: the client and
		// its redirect URI are not checked yet, and checking them may mean
		// the very fetch this limit holds back (RFC 6749 4.1.2.1).
		w.Header().Set("Retry-After", retryAfter(retry))
		renderError(w, http.StatusTooManyRequests, "Too many sign-in requests from here. Wait a minute and try again.")
		return
	}
	ar, repeated := fromQuery(r.URL.Query())
	c, aerr := s.check(r.Context(), &ar, repeated, mayFetch)
	// Client ids and redirect URIs are not secrets, and the first M1 connect
	// needs them on record (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/M1-notes.md section 2). State, challenge
	// and the raw query are not logged.
	errCode := ""
	if aerr != nil {
		errCode = aerr.code
	}
	s.logf("oauth: authorize client_id=%q redirect_uri=%q scope=%q error=%q", ar.ClientID, ar.RedirectURI, ar.Scope, errCode)
	if aerr != nil {
		s.fail(w, r, ar, aerr)
		return
	}
	raw, err := json.Marshal(ar)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Something went wrong.")
		return
	}
	s.signIn.Begin(w, signin.Request{Raw: string(raw), ClientName: c.display(ar.RedirectURI)})
}

// Describe validates a stored request for the sign-in pages and returns the
// name to show. It is signin.Handler.Describe.
//
// It never fetches a CIMD document. Its input comes from an unauthenticated
// form post, so a fetch here would let anyone make the server fetch any
// public URL without going through the /authorize limit. /authorize fetched
// the document moments before and it is cached for at least the sign-in TTL;
// if it is gone, the person starts again from the app.
func (s *Server) Describe(raw string) (string, error) {
	ar, err := decodeRaw(raw)
	if err != nil {
		return "", err
	}
	c, aerr := s.check(context.Background(), &ar, "", cacheOnly)
	if aerr != nil {
		return "", errors.New(aerr.desc)
	}
	return c.display(ar.RedirectURI), nil
}

// Complete runs once person p has signed in, in the browser that started
// the request. raw came back from a hidden form field, so it is checked
// again in full, exactly as /authorize checked it, before a code is issued.
// It is signin.Handler.Complete.
func (s *Server) Complete(w http.ResponseWriter, r *http.Request, p store.Person, raw string) {
	ar, err := decodeRaw(raw)
	if err != nil {
		renderError(w, http.StatusBadRequest, "This sign-in request is not valid.")
		return
	}
	// The person has signed in by now, so a refetch here is bounded by the
	// sign-in limits (PRD 9.1).
	c, aerr := s.check(r.Context(), &ar, "", mayFetch)
	if aerr != nil {
		s.logf("oauth: complete client_id=%q refused: %s", ar.ClientID, aerr.code)
		s.fail(w, r, ar, aerr)
		return
	}
	if c.cimd {
		// oauth_codes refers to oauth_clients.
		if err := s.store.SaveCIMDClient(r.Context(), store.OAuthClient{ID: c.id, Name: c.name, RedirectURIs: c.redirectURIs}); err != nil {
			s.serverError(w, err)
			return
		}
	}
	code := randomToken()
	if err := s.store.CreateOAuthCode(r.Context(), store.NewOAuthCode{
		CodeHash: hashToken(code), ClientID: c.id, PersonID: p.ID, Challenge: ar.Challenge,
		RedirectURI: ar.RedirectURI, Scope: ar.Scope, Resource: ar.Resource, TTL: CodeTTL,
	}); err != nil {
		s.serverError(w, err)
		return
	}
	s.logf("oauth: code issued client_id=%q person=%d", c.id, p.ID)
	s.redirect(w, r, ar, url.Values{"code": {code}})
}

func (s *Server) serverError(w http.ResponseWriter, err error) {
	s.logf("oauth: %v", err)
	renderError(w, http.StatusInternalServerError, "Something went wrong on the server.")
}

// fail answers a failed authorization request: back to the client with
// iss when the redirect URI is trusted, otherwise an error page.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, ar authRequest, aerr *authError) {
	if !aerr.redirect {
		renderError(w, http.StatusBadRequest, "The request from the app is not valid: "+aerr.desc+".")
		return
	}
	s.redirect(w, r, ar, url.Values{"error": {aerr.code}, "error_description": {aerr.desc}})
}

// redirect sends the browser to the client's callback with params, state
// and iss. iss is on every authorization response, errors included
// (RFC 9207; ChatGPT needs it for its stable redirect).
func (s *Server) redirect(w http.ResponseWriter, r *http.Request, ar authRequest, params url.Values) {
	u, err := url.Parse(ar.RedirectURI)
	if err != nil {
		renderError(w, http.StatusBadRequest, "The app's return address is not valid.")
		return
	}
	q := u.Query()
	for k, vs := range params {
		q[k] = vs
	}
	if ar.State != "" {
		q.Set("state", ar.State)
	}
	q.Set("iss", s.issuer)
	u.RawQuery = q.Encode()
	w.Header().Set("Cache-Control", "no-store")
	status := http.StatusFound
	if r.Method == http.MethodPost {
		status = http.StatusSeeOther // the browser follows with GET
	}
	http.Redirect(w, r, u.String(), status)
}
