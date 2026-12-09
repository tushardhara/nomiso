package signin

import (
	"crypto/rand"
	"encoding/base64"
	"html/template"
	"net/http"

	"github.com/tushardhara/nomiso/internal/store"
)

// setSecurityHeaders applies to every sign-in response. Pages that run the
// poll script replace the CSP with one that allows their nonce.
func setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
}

var pages = template.Must(template.New("layout").Parse(`{{define "head"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Nōmiso sign-in</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:28rem;margin:4rem auto;padding:0 1rem;color:#222}
input{font:inherit;padding:.5rem;width:100%;box-sizing:border-box;margin:.25rem 0 1rem}
button{font:inherit;padding:.5rem 1rem;cursor:pointer}.note{color:#555;font-size:.9rem}.err{color:#a00}</style>
</head><body><h1>Nōmiso</h1>{{end}}
{{define "client"}}{{if .ClientName}}<p><strong>{{.ClientName}}</strong> wants to connect to your Nōmiso account.</p>{{end}}{{end}}

{{define "email"}}{{template "head"}}{{template "client" .Req}}
{{if .Msg}}<p class="err">{{.Msg}}</p>{{end}}
<form method="post" action="/signin">
<label for="email">Your email address</label>
<input id="email" name="email" type="email" autocomplete="email" required autofocus>
{{if .Req.Raw}}<input type="hidden" name="oauth_request" value="{{.Req.Raw}}">{{end}}
<button>Email me a sign-in code</button>
</form></body></html>{{end}}

{{define "wait"}}{{template "head"}}{{template "client" .Req}}
<p>If that address is registered, we sent it an email with a 6-digit code and a link. If you asked more than once, use the newest email.</p>
{{if .Msg}}<p class="err">{{.Msg}}</p>{{end}}
<form method="post" action="/signin/code">
<label for="code">Code</label>
<input id="code" name="code" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9 ]*" required autofocus>
<button>Sign in</button>
</form>
<form id="continue" method="post" action="/signin/continue">
<p class="note">Or open the link from the email, on any device. This tab continues by itself.
<button>Continue</button></p>
</form>
<script nonce="{{.Nonce}}">
(function(){var t=setInterval(function(){fetch("/signin/status",{credentials:"same-origin"}).then(function(r){return r.json()}).then(function(s){
if(s.state==="confirmed"){clearInterval(t);document.getElementById("continue").submit()}
else if(s.state!=="pending"){clearInterval(t)}}).catch(function(){})},2000)})();
</script></body></html>{{end}}

{{define "confirm"}}{{template "head"}}{{template "client" .Req}}
<p>Confirm the sign-in you asked for at {{.Created}} (UTC).</p>
<p class="note">Only confirm if you just started signing in to Nōmiso yourself.</p>
<form method="post" action="/signin/link">
<input type="hidden" name="t" value="{{.Token}}">
<button>Confirm sign-in</button>
</form></body></html>{{end}}

{{define "message"}}{{template "head"}}<h2>{{.Title}}</h2><p>{{.Msg}}</p></body></html>{{end}}
`))

func render(w http.ResponseWriter, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = pages.ExecuteTemplate(w, name, data)
}

func (h *Handler) renderEmailForm(w http.ResponseWriter, req Request, msg string) {
	render(w, http.StatusOK, "email", struct {
		Req Request
		Msg string
	}{req, msg})
}

func (h *Handler) renderWait(w http.ResponseWriter, req Request, msg string) {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	nonce := base64.RawURLEncoding.EncodeToString(b)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'nonce-"+nonce+
		"'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	render(w, http.StatusOK, "wait", struct {
		Req        Request
		Msg, Nonce string
	}{req, msg, nonce})
}

func (h *Handler) renderConfirm(w http.ResponseWriter, req Request, token, created string) {
	if len(created) >= 16 {
		created = created[:10] + " " + created[11:16]
	}
	render(w, http.StatusOK, "confirm", struct {
		Req            Request
		Token, Created string
	}{req, token, created})
}

func (h *Handler) renderMessage(w http.ResponseWriter, title, msg string) {
	render(w, http.StatusOK, "message", struct{ Title, Msg string }{title, msg})
}

// renderEnded explains why a code or link no longer works.
func (h *Handler) renderEnded(w http.ResponseWriter, out store.SigninOutcome) {
	msg := "This sign-in is not valid. Start again."
	switch out {
	case store.SigninExpired:
		msg = "This sign-in has expired. Codes and links last 10 minutes. Start again."
	case store.SigninUsed:
		msg = "This sign-in was already used. Start again if you need to."
	case store.SigninDead:
		msg = "Too many wrong codes. Start again."
	}
	render(w, http.StatusBadRequest, "message", struct{ Title, Msg string }{"Sign-in not completed", msg})
}
