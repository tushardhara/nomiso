package signin

import (
	"html/template"
	"net/http"

	"github.com/tushardhara/nomiso/internal/store"
	"github.com/tushardhara/nomiso/internal/ui"
)

// setSecurityHeaders applies to every sign-in response. The pages run no
// script. form-action also lists h.FormAction: the code form's response
// redirects an OAuth sign-in to the client's callback, and Chrome applies
// form-action to that redirect too.
func (h *Handler) setSecurityHeaders(w http.ResponseWriter) {
	formAction := "'self'"
	if h.FormAction != "" {
		formAction += " " + h.FormAction
	}
	hd := w.Header()
	hd.Set("Content-Security-Policy", "default-src 'none'; "+ui.CSP+"; form-action "+formAction+"; frame-ancestors 'none'; base-uri 'none'")
	hd.Set("X-Frame-Options", "DENY")
	hd.Set("Referrer-Policy", "no-referrer")
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Content-Type-Options", "nosniff")
}

var pages = template.Must(template.New("layout").Funcs(template.FuncMap{"styleURL": ui.StyleURL}).Parse(`{{define "head"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Nōmiso sign-in</title>
<link rel="stylesheet" href="{{styleURL}}"><link rel="icon" href="/assets/mark.svg" type="image/svg+xml">
</head><body class="solo"><main class="solo"><img class="art" src="/assets/island.webp" alt="" width="1672" height="941">
<h1><img src="/assets/mark.svg" alt="" width="52" height="48">Nōmiso</h1>{{end}}
{{define "client"}}{{if .ClientName}}<p><strong>{{.ClientName}}</strong> wants to connect to your Nōmiso account.</p>{{end}}{{end}}

{{define "email"}}{{template "head"}}{{template "client" .Req}}
{{if .FirstRun}}<p class="note">No one is set up yet. On the server, run: <code>nomisod admin bootstrap NAME EMAIL</code> (docs/admin.md).</p>{{end}}
{{if .Msg}}<p class="err">{{.Msg}}</p>{{end}}
<form method="post" action="/signin">
<label for="email">Your email address</label>
<input id="email" name="email" type="email" autocomplete="email" required autofocus>
{{if .Req.Raw}}<input type="hidden" name="oauth_request" value="{{.Req.Raw}}">{{end}}
<button class="primary">Email me a sign-in code</button>
</form>
<p class="note"><a href="/about">What Nōmiso stores, and who sees it</a></p></main></body></html>{{end}}

{{define "wait"}}{{template "head"}}{{template "client" .Req}}
<p>If that address is registered, we sent it an email with a 6-digit code and a link. If you asked more than once, use the newest email.</p>
{{if .Msg}}<p class="err">{{.Msg}}</p>{{end}}
<form method="post" action="/signin/code">
<label for="code">Code</label>
<input id="code" name="code" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9 ]*" required autofocus>
<button class="primary">Sign in</button>
</form>
<p class="note">The link in the email works only in this browser. On another device, type the code here instead.</p>
</main></body></html>{{end}}

{{define "message"}}{{template "head"}}<h2>{{.Title}}</h2><p>{{.Msg}}</p></main></body></html>{{end}}
`))

func render(w http.ResponseWriter, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = pages.ExecuteTemplate(w, name, data)
}

type emailData struct {
	Req      Request
	Msg      string
	FirstRun bool // nobody is registered yet
}

func (h *Handler) renderEmailForm(w http.ResponseWriter, req Request, msg string) {
	render(w, http.StatusOK, "email", emailData{Req: req, Msg: msg})
}

// emailPage is GET /signin. On an installation with nobody in it yet, it
// says how to add the first admin on the server; there is no signup here.
func (h *Handler) emailPage(w http.ResponseWriter, r *http.Request) {
	has, err := h.Store.HasPeople(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	render(w, http.StatusOK, "email", emailData{FirstRun: !has})
}

func (h *Handler) renderWait(w http.ResponseWriter, req Request, msg string) {
	render(w, http.StatusOK, "wait", struct {
		Req Request
		Msg string
	}{req, msg})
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
