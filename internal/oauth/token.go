package oauth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/tushardhara/nomiso/internal/store"
)

var (
	errWrongClient = errors.New("refresh token was issued to another client")
	errWrongTarget = errors.New("refresh token was issued for another resource")
)

// token is the token endpoint: authorization_code and refresh_token,
// form-encoded. Every client is public (token_endpoint_auth_method none):
// the code is bound to the client by PKCE, and a refresh token to the
// client it was issued to.
func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if ok, retry := s.limitIP(s.tokenIP, r, s.now()); !ok {
		tooMany(w, retry)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "body must be application/x-www-form-urlencoded")
		return
	}
	v := r.PostForm
	for k, vs := range v {
		if len(vs) > 1 {
			oauthError(w, http.StatusBadRequest, "invalid_request", k+" is repeated")
			return
		}
	}
	grant := v.Get("grant_type")
	clientID := v.Get("client_id")
	if clientID == "" {
		// A public client may still use HTTP Basic with an empty password.
		if id, _, ok := r.BasicAuth(); ok {
			clientID, _ = url.QueryUnescape(id)
		}
	}
	if clientID == "" {
		s.logf("oauth: token grant=%q error=invalid_client", grant)
		oauthError(w, http.StatusUnauthorized, "invalid_client", "client_id is required")
		return
	}
	// Checked before any code or refresh token is touched, so a malformed
	// request neither burns a code nor rotates a token.
	if res := v.Get("resource"); res != "" && res != s.resource {
		s.logf("oauth: token grant=%q client_id=%q error=invalid_target", grant, clientID)
		oauthError(w, http.StatusBadRequest, "invalid_target", "resource must be "+s.resource)
		return
	}
	switch grant {
	case "authorization_code":
		s.exchangeCode(w, r, clientID, v)
	case "refresh_token":
		s.refresh(w, r, clientID, v)
	case "":
		oauthError(w, http.StatusBadRequest, "invalid_request", "grant_type is required")
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
	}
}

func (s *Server) exchangeCode(w http.ResponseWriter, r *http.Request, clientID string, v url.Values) {
	fail := func(desc string) {
		s.logf("oauth: token grant=authorization_code client_id=%q error=invalid_grant reason=%q", clientID, desc)
		oauthError(w, http.StatusBadRequest, "invalid_grant", desc)
	}
	code := v.Get("code")
	if code == "" {
		oauthError(w, http.StatusBadRequest, "invalid_request", "code is required")
		return
	}
	// Single use, whatever happens next. A second use revokes the tokens the
	// first one got (RFC 6749 4.1.2), so the family is fixed before the take.
	family := randomToken()
	ac, err := s.store.TakeOAuthCode(r.Context(), hashToken(code), family)
	switch {
	case errors.Is(err, store.ErrCodeReused):
		s.logf("oauth: token grant=authorization_code client_id=%q error=invalid_grant reason=code reused; tokens issued from it revoked", clientID)
		oauthError(w, http.StatusBadRequest, "invalid_grant", "code is unknown or already used")
		return
	case errors.Is(err, store.ErrNotFound):
		fail("code is unknown or already used")
		return
	case err != nil:
		s.tokenServerError(w, err)
		return
	case ac.Expired:
		fail("code expired")
		return
	case ac.ClientID != clientID:
		fail("code was issued to another client")
		return
	case v.Get("redirect_uri") != "" && v.Get("redirect_uri") != ac.RedirectURI:
		fail("redirect_uri does not match")
		return
	case !VerifyPKCE(v.Get("code_verifier"), ac.Challenge):
		fail("PKCE verification failed")
		return
	case ac.Resource != s.resource:
		oauthError(w, http.StatusBadRequest, "invalid_target", "code was issued for another resource")
		return
	}
	access, refresh := randomToken(), randomToken()
	err = s.store.IssueOAuthTokens(r.Context(), store.NewOAuthTokens{
		PersonID: ac.PersonID, ClientID: ac.ClientID, Scope: ac.Scope, Resource: ac.Resource,
		Family: family, AccessHash: hashToken(access), RefreshHash: hashToken(refresh),
		AccessTTL: AccessTTL, RefreshTTL: RefreshTTL, CodeHash: hashToken(code),
	})
	if errors.Is(err, store.ErrCodeReused) {
		fail("code is unknown or already used")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		fail("the person is disabled")
		return
	}
	if err != nil {
		s.tokenServerError(w, err)
		return
	}
	s.logf("oauth: token grant=authorization_code client_id=%q person=%d scope=%q", clientID, ac.PersonID, ac.Scope)
	writeTokens(w, access, refresh, ac.Scope)
}

// refresh rotates a refresh token (PRD 9.2; the MCP spec requires rotation
// for public clients). Reusing a rotated token revokes its whole family,
// unless the same client presents it within RefreshGrace of the rotation.
func (s *Server) refresh(w http.ResponseWriter, r *http.Request, clientID string, v url.Values) {
	old := v.Get("refresh_token")
	if old == "" {
		oauthError(w, http.StatusBadRequest, "invalid_request", "refresh_token is required")
		return
	}
	// The scope parameter is ignored: the grant keeps its original scope,
	// and the response says which.
	access, refresh := randomToken(), randomToken()
	g, err := s.store.RotateRefresh(r.Context(), store.Rotation{
		OldHash:  hashToken(old),
		ClientID: clientID,
		Grace:    RefreshGrace,
		Check: func(g store.RefreshGrant) error {
			if g.ClientID != clientID {
				return errWrongClient
			}
			if g.Resource != s.resource {
				return errWrongTarget
			}
			return nil
		},
		AccessHash: hashToken(access), RefreshHash: hashToken(refresh),
		AccessTTL: AccessTTL, RefreshTTL: RefreshTTL,
	})
	switch {
	case errors.Is(err, errWrongTarget):
		oauthError(w, http.StatusBadRequest, "invalid_target", "refresh token was issued for another resource")
		return
	case errors.Is(err, store.ErrRefreshReused):
		s.logf("oauth: token grant=refresh_token client_id=%q error=invalid_grant reason=reused; family revoked", clientID)
		oauthError(w, http.StatusBadRequest, "invalid_grant", "refresh token is unknown, expired or already used")
		return
	case errors.Is(err, store.ErrRefreshRotated):
		s.logf("oauth: token grant=refresh_token client_id=%q error=invalid_grant reason=reused within %v of rotation; family kept", clientID, RefreshGrace)
		oauthError(w, http.StatusBadRequest, "invalid_grant", "refresh token is unknown, expired or already used")
		return
	case errors.Is(err, store.ErrNotFound), errors.Is(err, errWrongClient):
		s.logf("oauth: token grant=refresh_token client_id=%q error=invalid_grant", clientID)
		oauthError(w, http.StatusBadRequest, "invalid_grant", "refresh token is unknown, expired or already used")
		return
	case err != nil:
		s.tokenServerError(w, err)
		return
	}
	s.logf("oauth: token grant=refresh_token client_id=%q person=%d", clientID, g.Person.ID)
	writeTokens(w, access, refresh, g.Scope)
}

func (s *Server) tokenServerError(w http.ResponseWriter, err error) {
	s.logf("oauth: token: %v", err)
	oauthError(w, http.StatusInternalServerError, "server_error", "something went wrong")
}

func writeTokens(w http.ResponseWriter, access, refresh, scope string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    int(AccessTTL.Seconds()),
		"refresh_token": refresh,
		"scope":         scope,
	})
}

// VerifyPKCE checks an S256 code verifier against its challenge
// (RFC 7636 section 4.6). The plain method is not supported.
func VerifyPKCE(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 || challenge == "" {
		return false
	}
	for _, ch := range verifier {
		if !(ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || strings.ContainsRune("-._~", ch)) {
			return false
		}
	}
	sum := sha256.Sum256([]byte(verifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(want), []byte(challenge)) == 1
}
