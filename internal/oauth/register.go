package oauth

import (
	"encoding/json"
	"net/http"

	"github.com/tushardhara/nomiso/internal/store"
)

const maxRegisteredRedirects = 10

// register is RFC 7591 dynamic client registration, the fallback for
// clients that do not use CIMD. The MCP spec 2026-07-28 deprecates it but
// keeps it for at least twelve months (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/M1-notes.md section 1).
//
// Every redirect URI must be on the allowlist, or nothing is registered.
// Every client is registered as public (token_endpoint_auth_method none),
// whatever it asks for: RFC 7591 section 2 lets the server replace a
// requested value, and the response says what was registered.
func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	if ok, retry := s.limitIP(s.registerIP, r, now); !ok {
		tooMany(w, retry)
		return
	}
	var req struct {
		RedirectURIs            []string `json:"redirect_uris"`
		ClientName              string   `json:"client_name"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "body is not valid JSON")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > maxRegisteredRedirects {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris must list 1 to 10 URIs")
		return
	}
	for _, u := range req.RedirectURIs {
		if !AllowedRedirect(u) {
			s.logf("oauth: register refused redirect_uri=%q", u)
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri",
				"redirect URI not allowed: only Claude's and ChatGPT's callbacks and loopback addresses are accepted")
			return
		}
	}
	// Counted only for a registration that would be stored, so junk
	// requests cannot use up everyone's hourly budget.
	if ok, retry := s.registerAll.allow("all", now); !ok {
		s.logf("oauth: register: server-wide limit of %d an hour reached", registerPerHour)
		tooMany(w, retry)
		return
	}
	c := store.OAuthClient{ID: "nmc_" + randomToken()[:22], Name: cleanName(req.ClientName), RedirectURIs: req.RedirectURIs}
	if err := s.store.CreateOAuthClient(r.Context(), c); err != nil {
		s.tokenServerError(w, err)
		return
	}
	s.logf("oauth: register client_id=%q name=%q redirect_uris=%q asked_auth_method=%q",
		c.ID, c.Name, c.RedirectURIs, req.TokenEndpointAuthMethod)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  c.ID,
		"client_id_issued_at":        now.Unix(),
		"client_name":                c.Name,
		"redirect_uris":              c.RedirectURIs,
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
	})
}
