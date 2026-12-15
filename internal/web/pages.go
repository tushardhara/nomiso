package web

import (
	"html/template"
	"net/http"
	"time"

	"github.com/tushardhara/nomiso/internal/org"
)

// base is what every page's layout needs.
type base struct {
	Title  string
	Person string // the signed-in person's name, or ""
	CSRF   string // for the sign-out form
	Org    org.Org
	Zone   string // the team's zone after a clock time, such as "UTC" (org.ZoneLabel)
	Admin  bool   // shows the Admin link
}

var pages = template.Must(template.New("pages").Parse(`
{{define "head"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · Nōmiso</title>
<style>
body{font:16px/1.5 system-ui,sans-serif;max-width:46rem;margin:2rem auto;padding:0 1rem;color:#222}
header{display:flex;flex-wrap:wrap;gap:.5rem 1rem;align-items:baseline;border-bottom:1px solid #ddd;padding-bottom:.5rem;margin-bottom:1rem}
header nav{display:flex;flex-wrap:wrap;gap:.25rem 1rem;align-items:baseline}
form.inline{display:inline;margin:0}
button{font:inherit;padding:.35rem .9rem;cursor:pointer}
button.link{border:0;background:none;padding:0;color:#06c;text-decoration:underline}
textarea,input[type=text],select{font:inherit;padding:.4rem;box-sizing:border-box;width:100%;margin:.2rem 0 .6rem}
textarea.chat{min-height:18rem;font-family:ui-monospace,monospace;font-size:.9rem}
.note{color:#555;font-size:.9rem}.err{color:#a00}.ok{color:#060}
.item{border:1px solid #ddd;border-radius:6px;padding:.75rem 1rem;margin:1rem 0}
.item h3{margin:.1rem 0 .3rem;font-size:1.05rem}
.meta{color:#555;font-size:.85rem}
.tag{display:inline-block;border:1px solid #bbb;border-radius:4px;padding:0 .35rem;font-size:.8rem;margin-right:.3rem}
.proposal{border-color:#c90;color:#850}
table{border-collapse:collapse;width:100%}td,th{border:1px solid #ddd;padding:.4rem;text-align:left;vertical-align:top}
details{margin:.3rem 0}pre{white-space:pre-wrap;font:inherit}
</style>
</head><body>
<header><strong>Nōmiso</strong>
<nav>{{if .Person}}<a href="/">My page</a><a href="/team">Team</a><a href="/threads">Threads</a><a href="/insights">Insights</a><a href="/paste">Paste a chat</a><a href="/about">About</a>{{if .Admin}}<a href="/admin">Admin</a>{{end}}
<form class="inline" method="post" action="/signout"><input type="hidden" name="csrf" value="{{.CSRF}}"><button class="link">Sign out ({{.Person}})</button></form>
{{else}}<a href="/about">About</a><a href="/signin">Sign in</a>{{end}}</nav></header>
<main>{{end}}
{{define "foot"}}</main></body></html>{{end}}

{{define "message"}}{{template "head" .}}<h1>{{.Title}}</h1><p>{{.Msg}}</p>
{{if .Person}}<p><a href="/">Back to My page</a></p>{{end}}{{template "foot"}}{{end}}

{{define "kindtags"}}<span class="tag">{{.Kind}}</span><span class="tag">{{.Evidence}}</span>{{if .Proposed}}<span class="tag proposal">proposed decision</span>{{end}}{{end}}

{{define "me"}}{{template "head" .}}
<h1>My page</h1>
{{if .Msg}}<p class="ok">{{.Msg}}</p>{{end}}
{{if .Older}}<p class="note">It had replaced entry #{{.Older}}, which is no longer marked as replaced and reads as current again. Withdraw that one too if it should go.</p>{{end}}
{{if .Offer}}<p class="note">Entry #{{.Offer}} was in a digest already emailed to the team. Emails cannot be recalled. You can send everyone a one-line notice that it was withdrawn: its number and the digest's date, nothing of its text.</p>
<form method="post" action="/entries/{{.Offer}}/correction"><input type="hidden" name="csrf" value="{{.CSRF}}"><button>Email the correction notice</button></form>{{end}}
<p>Everything you share is visible to {{.Org.Everyone}}. <a href="/paste">Paste a chat</a> to share items from it. See what the team knows, topic by topic, in the <a href="/threads">research threads</a>.</p>

<h2>Capture status</h2>
{{if .Captures}}<p class="note">Your last capture from each source, as the team sees it in the digest:</p>
<ul>{{range .Captures}}<li>{{.Source}}: {{.Last}}</li>{{end}}</ul>
{{else}}<p>No captures received yet.</p>{{end}}

{{if .Drafts}}<h2>Drafts</h2>
<p class="note">Only you can see drafts. They are deleted 14 days after they were saved unless you share them.</p>
<form method="post" action="/entries/share-all"><input type="hidden" name="csrf" value="{{.CSRF}}"><button>Share all {{len .Drafts}} drafts</button></form>
{{range .Drafts}}<div class="item"><h3>{{.Title}}</h3>
<div class="meta">{{template "kindtags" .}} #{{.ID}} · saved {{.When}} from {{.Source}}</div>
<pre>{{.Body}}</pre>{{if .Detail}}<details><summary>Detail</summary><pre>{{.Detail}}</pre></details>{{end}}
<form class="inline" method="post" action="/entries/{{.ID}}/share"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button>Share</button></form>
<details><summary>Delete…</summary><form method="post" action="/entries/{{.ID}}/withdraw"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button>Delete draft #{{.ID}} for good</button></form></details>
</div>{{end}}{{end}}

<h2>My recent entries</h2>
{{if .Shared}}{{range .Shared}}<div class="item"><h3>{{.Title}}</h3>
<div class="meta">{{template "kindtags" .}} #{{.ID}} · shared {{.When}} from {{.Source}}</div>
<pre>{{.Body}}</pre>{{if .Detail}}<details><summary>Detail</summary><pre>{{.Detail}}</pre></details>{{end}}
<details><summary>Withdraw…</summary><p class="note">Withdrawing removes the title and text for good, takes the entry out of search, and drops it from the team's summaries, links, insights and stored digests. Digests already emailed cannot be recalled; you can send a one-line correction notice.</p>
<form method="post" action="/entries/{{.ID}}/withdraw"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button>Withdraw #{{.ID}}</button></form></details>
</div>{{end}}{{else}}<p>You have not shared anything yet.</p>{{end}}
{{template "foot"}}{{end}}

{{define "threads"}}{{template "head" .}}
<h1>Research threads</h1>
<p>Nōmiso files each shared entry in a research thread within a minute. Counts include your own drafts, which only you can see.</p>
{{if .Threads}}<table><tr><th>Thread</th><th>State</th><th>Entries</th><th>Contributors</th><th>Last activity</th></tr>
{{range .Threads}}<tr><td><a href="/threads/{{.ID}}">{{.Title}}</a></td><td>{{.State}}{{if .Stale}} <span class="tag">needs refresh</span>{{end}}</td><td>{{.Entries}}</td><td>{{.Contributors}}</td><td>{{.LastActive}}</td></tr>
{{end}}</table>
{{else}}<p>No research threads yet.</p>{{end}}
{{template "foot"}}{{end}}

{{define "thread"}}{{template "head" .}}
<p><a href="/threads">All threads</a></p>
<h1>{{.Title}}</h1>
{{if .Msg}}<p class="ok">{{.Msg}}</p>{{end}}
<p class="meta">Thread #{{.ID}} · <span class="tag">{{.State}}</span> · last activity {{.Updated}} · contributors: {{if .Contributors}}{{.Contributors}}{{else}}none yet{{end}}</p>
<h2>Objective</h2>
<p>{{.Objective}}</p>
<h2>Current understanding</h2>
{{if .Understanding}}<pre>{{.Understanding}}</pre>
{{if .Stale}}<p class="note">Entries changed since this was written. It is refreshed nightly.</p>{{end}}
{{else}}<p class="note">Not summarised yet. The entries below are everything the team has shared here.</p>{{end}}
{{if .Revisions}}<p class="note">Earlier understandings were replaced on: {{range $i, $r := .Revisions}}{{if $i}}, {{end}}{{$r}}{{end}}.</p>{{end}}

<h2>Entries</h2>
{{range .Entries}}<div class="item" id="e{{.ID}}"><h3>{{.Title}}</h3>
<div class="meta">{{template "kindtags" .}}{{if .Draft}}<span class="tag">draft: only you see it</span>{{end}}{{if .Resolved}}<span class="tag">resolved</span>{{end}} #{{.ID}} · {{.Author}} · {{.When}}{{if .SupersededBy}} · <strong>superseded by #{{.SupersededBy}}</strong>{{end}}</div>
<pre>{{.Body}}</pre>{{if .Detail}}<details><summary>Detail</summary><pre>{{.Detail}}</pre></details>{{end}}
</div>{{else}}<p>No entries you can see.</p>{{end}}

<h2>Links</h2>
{{if .Links}}{{range .Links}}<div class="item{{if .Proposed}} proposal{{end}}">
<div class="meta">{{if .Proposed}}<span class="tag proposal">{{if eq .Origin "ai"}}AI proposal{{else}}proposal{{end}}, not confirmed</span>{{else}}<span class="tag">confirmed</span>{{end}} link #{{.ID}}</div>
<p>#{{.From}} {{.FromTitle}}{{if .FromElsewhere}} ({{if .FromThread}}<a href="/threads/{{.FromThread}}">another thread</a>{{else}}in no thread{{end}}){{end}}
<strong>{{.Relation}}</strong>
#{{.To}} {{.ToTitle}}{{if .ToElsewhere}} ({{if .ToThread}}<a href="/threads/{{.ToThread}}">another thread</a>{{else}}in no thread{{end}}){{end}}</p>
{{if .Note}}<p class="note">{{.Note}}</p>{{end}}
{{if .Proposed}}<form class="inline" method="post" action="/links/{{.ID}}/confirm"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="thread" value="{{$.ID}}"><button>Confirm</button></form>
<form class="inline" method="post" action="/links/{{.ID}}/dismiss"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="thread" value="{{$.ID}}"><button>Dismiss</button></form>{{end}}
</div>{{end}}
{{else}}<p>No links yet.</p>{{end}}
{{template "foot"}}{{end}}

{{define "paste"}}{{template "head" .}}
<h1>Paste a chat</h1>
{{if .Msg}}<p class="err">{{.Msg}}</p>{{end}}
{{if .Available}}
<p>Paste a whole chat from Claude or ChatGPT and press Extract. Nōmiso proposes the findings, hypotheses, experiments, decisions and questions in it. Nothing is shared until you tick items and press Share.</p>
<form method="post" action="/paste"><input type="hidden" name="csrf" value="{{.CSRF}}">
<label for="chat">The chat (at most {{.MaxKB}} KB)</label>
<textarea class="chat" id="chat" name="chat" required autofocus></textarea>
<button>Extract</button></form>
<p class="note">The text is checked for keys and passwords first, and refused if it has any. It is then sent to the Claude API for extraction and deleted from Nōmiso as soon as the extraction is done. Do not paste personal chats.</p>
{{else}}<p>Extraction is not available on this server: no language model is configured. Nothing was stored. Ask whoever runs Nōmiso to set it up, or share from Claude or ChatGPT with "nomiso sync".</p>{{end}}
{{template "foot"}}{{end}}

{{define "preview"}}{{template "head" .}}
<h1>Proposed entries</h1>
{{if .Msg}}<p class="err">{{.Msg}}</p>{{end}}
<p>Tick the items to share, edit them if needed, and press Share. Nothing is stored until then, and only the ticked items are shared, with everyone on the team. The pasted text has already been deleted.</p>
<form method="post" action="/paste/share"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="capture" value="{{.CaptureID}}">
{{range $it := .Items}}<div class="item">
<label><input type="checkbox" name="pick" value="{{$it.Index}}"{{if $it.Picked}} checked{{end}}> <strong>Share this item</strong></label>
{{if $it.Problem}}<p class="err">{{$it.Problem}}</p>{{end}}
<label for="kind_{{$it.Index}}">Kind</label><select id="kind_{{$it.Index}}" name="kind_{{$it.Index}}">{{range $.Kinds}}<option{{if eq . $it.Kind}} selected{{end}}>{{.}}</option>{{end}}</select>
<label for="evidence_{{$it.Index}}">Evidence</label><select id="evidence_{{$it.Index}}" name="evidence_{{$it.Index}}">{{range $.Evidences}}<option{{if eq . $it.Evidence}} selected{{end}}>{{.}}</option>{{end}}</select>
{{if eq $it.Kind "decision"}}<p class="note">A decision is shared as a proposed decision until a {{$.Org.Member}} confirms it.</p>{{end}}
<label for="title_{{$it.Index}}">Title (at most {{$.MaxTitle}} characters)</label><input type="text" id="title_{{$it.Index}}" name="title_{{$it.Index}}" value="{{$it.Title}}">
<label for="body_{{$it.Index}}">Body (at most {{$.MaxBody}} characters)</label><textarea id="body_{{$it.Index}}" name="body_{{$it.Index}}" rows="4">{{$it.Body}}</textarea>
<label for="detail_{{$it.Index}}">Detail (optional, at most {{$.MaxDetail}} characters)</label><textarea id="detail_{{$it.Index}}" name="detail_{{$it.Index}}" rows="3">{{$it.Detail}}</textarea>
</div>{{end}}
<button>Share the ticked items</button> <a href="/">Share nothing</a>
</form>
{{template "foot"}}{{end}}

{{define "shared"}}{{template "head" .}}
<h1>{{.Title}}</h1>
{{if .Repeated}}<p>This paste was already shared, so nothing new was stored. Its entries:</p>
{{else}}<p class="ok">Shared with the team now.</p>{{end}}
<ul>{{range .Entries}}<li>#{{.ID}} {{if .Title}}{{.Title}}{{else}}[{{.Status}}]{{end}} ({{.Kind}}, {{.Status}})</li>{{end}}</ul>
<p><a href="/">My page</a> · <a href="/paste">Paste another chat</a></p>
{{template "foot"}}{{end}}

{{define "about"}}{{template "head" .}}
<h1>About Nōmiso</h1>
<p>Nōmiso is the shared research memory of {{if .Org.IsPlayable}}the three Playable founders{{else}}{{.Org.Team}}{{end}}. It keeps findings, hypotheses, experiment results, proposed decisions and open questions from your AI chats and coding sessions, so the team knows what everyone has learned.</p>

<h2>Who sees what</h2>
<p><strong>Everything shared is visible to {{.Org.Everyone}}.</strong> Nothing shared is private within the team. Each entry shows who shared it and when.</p>
<p>A draft is visible only to its author, and is never sent to a language model. Drafts come only from saves nobody asked for (in the <code>asked</code> capture mode) and from repo hooks installed for review. A timer never shares a draft: it is deleted after 14 days unless its author shares it from My page.</p>

<h2>How things get in</h2>
<ul>
<li><strong>From Claude or ChatGPT.</strong> {{if eq .Mode "ask"}}In a work chat, the assistant asks once, at the end of its first reply: "Share this chat with Nōmiso? (yes / no)". After yes it saves what the chat finds, shared at once; after no it leaves the chat alone. Typing "nomiso sync" in any chat saves that chat's findings.{{else}}Type "nomiso sync" and the assistant saves the chat's findings, shared at once. Anything an assistant saves without being asked is a draft that only you can see.{{end}} This server runs in the <code>{{.Mode}}</code> capture mode.</li>
<li><strong>The paste box.</strong> Paste a chat, tick the items to share, press Share. Only the ticked items are stored. A chat that looks like it holds a key or password is refused before anything is stored or sent.</li>
<li><strong>Repo hooks</strong> (not available yet). In a work repo where you install the Nōmiso hook, Claude Code and Codex sessions will be summarised on your Mac and shared.</li>
</ul>

<h2>What is sent where</h2>
<table><tr><th>Data</th><th>Goes to</th></tr>
{{range .Flows}}<tr><td>{{.Data}}</td><td>{{.To}}</td></tr>{{end}}</table>

<h2>How long it is kept</h2>
<p>Entries: until withdrawn. Pasted chat text: deleted as soon as extraction is done, and never kept more than 24 hours. Drafts: 14 days. Audit and language-model usage records: 180 days. Backups: 30 days.</p>

<h2>Withdrawing</h2>
<p>You can withdraw any of your own entries from My page, or ask the assistant to delete it. Withdrawing removes its title and text and takes it out of search; its number stays, so older references show it as withdrawn. At the same time it is dropped from everything made from it: the research threads' summaries and their earlier versions, links, the nightly review's observations, and the stored copies of digests and meeting briefs. Nobody can withdraw or change someone else's entries.</p>
<p>Digest and brief emails already sent cannot be recalled. If a withdrawn entry was in one, you can send the team a one-line correction notice, which names the entry's number and the digest's date and nothing of its text. Copies of the database in backups are kept for 30 days, and text already sent to the language model provider for a summary is not recalled either.</p>
{{template "foot"}}{{end}}

{{define "admin"}}{{template "head" .}}
<h1>Admin</h1>
{{if .Msg}}<p class="{{if .Err}}err{{else}}ok{{end}}">{{.Msg}}</p>{{end}}
<p class="note">Admins look after this installation: who can sign in, and its settings. Like everyone, an admin can change or withdraw only their own entries, and cannot see anyone's drafts.</p>

<h2>1. Settings</h2>
<table>
<tr><th>Organization</th><td>{{if .Org.Name}}{{.Org.Name}}{{else}}not set: pages say "your team"{{end}}</td></tr>
<tr><th>Work context</th><td>{{if .Org.Context}}{{.Org.Context}}{{else}}not set{{end}}</td></tr>
<tr><th>Profile</th><td>{{.Org.Profile}}</td></tr>
<tr><th>Time zone</th><td>{{.ZoneName}}</td></tr>
<tr><th>Public URL</th><td>{{.PublicURL}}</td></tr>
<tr><th>Capture mode</th><td>{{.Mode}}</td></tr>
<tr><th>Email</th><td>{{if .MailOn}}configured{{else}}<span class="err">not configured: nobody can get a sign-in code or an invitation</span>{{end}}</td></tr>
<tr><th>People</th><td>{{.Enabled}} enabled, invitations included{{if .MaxPeople}}, of at most {{.MaxPeople}}; disabling someone frees a place{{else}}; no limit{{end}}</td></tr>
</table>
<p class="note">Settings come from the server's environment. Change them there and restart nomisod (docs/admin.md).</p>

<h2>2. People</h2>
<table><tr><th>Name</th><th>Email</th><th>Role</th><th>Status</th><th>Last seen</th><th></th></tr>
{{range .People}}<tr><td>{{.Name}}{{if .You}} (you){{end}}</td><td>{{.Email}}</td><td>{{if .Admin}}admin{{else}}member{{end}}</td><td>{{.Status}}</td><td>{{.LastSeen}}</td><td>
{{if or (eq .Status "invited") (eq .Status "expired")}}<form class="inline" method="post" action="/admin/people/{{.Name}}/reinvite"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button class="link">Invite again</button></form> {{end}}
{{if .Disabled}}<form class="inline" method="post" action="/admin/people/{{.Name}}/enable"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button class="link">Enable</button></form>
{{else if not .You}}<form class="inline" method="post" action="/admin/people/{{.Name}}/disable"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button class="link">Disable</button></form>{{end}}
{{if .Admin}}<form class="inline" method="post" action="/admin/people/{{.Name}}/unadmin"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button class="link">Remove admin</button></form>
{{else}}<form class="inline" method="post" action="/admin/people/{{.Name}}/admin"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button class="link">Make admin</button></form>{{end}}
</td></tr>
{{end}}</table>
<p class="note">Disabling ends every session and token the person holds at once; their shared entries stay.</p>

<h2>3. Invite a teammate</h2>
<form method="post" action="/admin/invite"><input type="hidden" name="csrf" value="{{.CSRF}}">
<label for="name">Short name, shown on their entries (a-z, 0-9 and -, starting with a letter)</label>
<input type="text" id="name" name="name" required maxlength="32" autocomplete="off">
<label for="email">Email address</label>
<input type="text" id="email" name="email" inputmode="email" autocomplete="off" required>
<button>Send invitation</button></form>
<p class="note">The email names {{.Org.Team}} and links to the sign-in page; it holds no password or code. They sign in with a one-time code sent to that address. The invitation is for their first sign-in and ends after {{.InviteDays}} days.</p>
{{template "foot"}}{{end}}
`))

func render(w http.ResponseWriter, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = pages.ExecuteTemplate(w, name, data)
}

// message shows a plain page with a title and one paragraph, without the
// signed-in navigation.
func (h *Handler) message(w http.ResponseWriter, status int, title, msg string) {
	render(w, status, "message", struct {
		base
		Msg string
	}{base{Title: title}, msg})
}

// messageFor is message with the signed-in navigation.
func (h *Handler) messageFor(w http.ResponseWriter, r request, status int, title, msg string) {
	render(w, status, "message", struct {
		base
		Msg string
	}{r.base(title), msg})
}

func (r request) base(title string) base {
	zone := r.zone
	if zone == nil {
		zone = time.UTC
	}
	return base{Title: title, Person: r.person.Name, CSRF: r.csrf, Org: r.org, Zone: org.ZoneLabel(zone), Admin: r.person.Admin}
}
