package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/org"
	"github.com/tushardhara/nomiso/internal/store"
)

// The admin page (open-source PRD section 3): the installation's settings
// and status, its people, and invitations. Only admins reach it; the store
// checks again, in the same transaction as each change, and writes its
// audit row.

type adminPerson struct {
	Name, Email, Status, LastSeen string
	Admin, Disabled, You          bool
}

type adminData struct {
	base
	Msg                       string
	Err                       bool
	ZoneName, PublicURL, Mode string
	MailOn                    bool
	InviteDays                int
	People                    []adminPerson
	// MaxPeople is the limit on enabled people (0: none); Enabled counts them.
	MaxPeople, Enabled int
}

// adminDone are the notes after an action; the query picks one by name.
var adminDone = map[string]string{
	"invite":   "Invitation sent.",
	"unsent":   "Saved, but the invitation email could not be sent. Check the email settings, then press Invite again.",
	"reinvite": "Invitation sent again; it ends a week from now.",
	"disable":  "Disabled: their sessions and tokens no longer work. Their shared entries stay.",
	"enable":   "Enabled: they can sign in again with a new code.",
	"admin":    "They are an admin now.",
	"unadmin":  "They are no longer an admin.",
}

// adminOnly answers 404 to anyone who is not an admin, as if /admin did
// not exist.
func adminOnly(fn handlerFunc) handlerFunc {
	return func(w http.ResponseWriter, r request) {
		if !r.person.Admin {
			http.NotFound(w, r.Request)
			return
		}
		fn(w, r)
	}
}

func (h *Handler) admin(w http.ResponseWriter, r request) {
	h.adminPage(w, r, http.StatusOK, adminDone[r.URL.Query().Get("done")], false)
}

func (h *Handler) adminPage(w http.ResponseWriter, r request, status int, msg string, isErr bool) {
	people, err := h.cfg.Store.People(r.Context())
	if err != nil {
		h.fail(w, "load the admin page", err)
		return
	}
	_, off := h.cfg.Mailer.(mail.Disabled)
	mode := h.cfg.CaptureMode
	if mode == "" {
		mode = "ask"
	}
	d := adminData{base: r.base("Admin"), Msg: msg, Err: isErr, ZoneName: h.cfg.Zone.String(), PublicURL: h.cfg.PublicURL,
		Mode: mode, MailOn: !off, InviteDays: int(store.InviteTTL / (24 * time.Hour)), MaxPeople: h.cfg.Store.MaxPeople()}
	now := h.cfg.Store.Now()
	for _, p := range people {
		if !p.Disabled {
			d.Enabled++
		}
		seen := "never"
		if p.LastSeen != "" {
			seen = h.when(p.LastSeen)
		}
		d.People = append(d.People, adminPerson{Name: p.Name, Email: p.Email, Status: p.Status(now), LastSeen: seen,
			Admin: p.Admin, Disabled: p.Disabled, You: p.ID == r.person.ID})
	}
	render(w, status, "admin", d)
}

// invite adds an invited person and emails them.
func (h *Handler) invite(w http.ResponseWriter, r request) {
	p, err := h.cfg.Store.Invite(r.Context(), r.person.ID, r.PostForm.Get("name"), r.PostForm.Get("email"))
	if err != nil {
		h.adminFail(w, r, err)
		return
	}
	h.adminDone(w, r, h.sendInvite(r, p, "invite"))
}

// personAction is one button in the people table.
func (h *Handler) personAction(w http.ResponseWriter, r request) {
	ctx, name, by := r.Context(), r.PathValue("name"), r.person.ID
	action := r.PathValue("action")
	var err error
	switch action {
	case "reinvite":
		var p store.Person
		if p, err = h.cfg.Store.Reinvite(ctx, by, name); err == nil {
			action = h.sendInvite(r, p, action)
		}
	case "disable":
		_, err = h.cfg.Store.DisablePersonBy(ctx, by, name)
	case "enable":
		err = h.cfg.Store.EnablePersonBy(ctx, by, name)
	case "admin", "unadmin":
		err = h.cfg.Store.SetAdmin(ctx, by, name, action == "admin")
	default:
		http.NotFound(w, r.Request)
		return
	}
	if err != nil {
		h.adminFail(w, r, err)
		return
	}
	h.adminDone(w, r, action)
}

func (h *Handler) adminDone(w http.ResponseWriter, r request, done string) {
	http.Redirect(w, r.Request, "/admin?done="+done, http.StatusSeeOther)
}

// adminFail shows the admin page again with why the action was refused.
func (h *Handler) adminFail(w http.ResponseWriter, r request, err error) {
	for _, c := range []struct {
		err    error
		status int
		msg    string
	}{
		{store.ErrInvalid, http.StatusBadRequest, "Use a short name of a-z, 0-9 and -, starting with a letter (at most 32 characters), and a plain email address."},
		{store.ErrExists, http.StatusConflict, "That name or address is already registered."},
		{store.ErrTooManyInvites, http.StatusTooManyRequests, "Too many invitations in the last hour. Try again later."},
		{store.ErrNotInvited, http.StatusConflict, "Only someone who has not signed in yet, and is not disabled, can be invited again."},
		{store.ErrSelf, http.StatusConflict, "You cannot disable yourself. Another admin can."},
		{store.ErrLastAdmin, http.StatusConflict, "That is the last admin. Make someone else an admin first."},
		{store.ErrNotFound, http.StatusNotFound, "There is no such person."},
		{store.ErrTooManyPeople, http.StatusConflict, "This installation has reached its limit of people. Disable someone, such as an unused invitation, to free a place."},
	} {
		if errors.Is(err, c.err) {
			h.adminPage(w, r, c.status, c.msg, true)
			return
		}
	}
	if errors.Is(err, store.ErrNotAdmin) {
		http.NotFound(w, r.Request)
		return
	}
	h.fail(w, "do that", err)
}

// sendInvite emails an invitation and returns done, or "unsent" if it
// could not be sent. It is sent while the admin waits, so they see a
// failure.
func (h *Handler) sendInvite(r request, p store.Person, done string) string {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	subject, text := inviteText(h.cfg.Org, r.person.Name, h.cfg.PublicURL, h.when(p.InviteExpires)+" "+org.ZoneLabel(h.cfg.Zone))
	if err := h.cfg.Mailer.Send(ctx, mail.Message{To: p.Email, Subject: subject, Text: text}); err != nil {
		h.cfg.Logf("web: invitation to %s not sent: %v", p.Name, err)
		return "unsent"
	}
	return done
}

// inviteText is an invitation's subject and text. It holds no token or
// code: sign-in is always by a code emailed at the time.
func inviteText(o org.Org, inviter, publicURL, expires string) (subject, text string) {
	subject = "Your invitation to Nōmiso"
	if o.Name != "" {
		subject = "Your invitation to " + o.Name + " on Nōmiso"
	}
	text = inviter + " invited you to Nōmiso, the shared research memory of " + o.Team() + ".\n\n" +
		"To join, sign in with this email address at:\n\n    " + publicURL + "/signin\n\n" +
		"Nōmiso emails you a one-time code each time you sign in; there is no password.\n" +
		"This invitation is for your first sign-in and ends on " + expires + ".\n" +
		"After that, ask an admin to invite you again.\n\n" +
		"If you did not expect this, ignore this email.\n"
	return subject, text
}
