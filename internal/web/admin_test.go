package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/org"
)

// newAdminEnv is newEnv with ada as the admin, a fake mailer and a named
// organization.
func newAdminEnv(t *testing.T) (*env, *mail.Fake) {
	t.Helper()
	fake := &mail.Fake{}
	acme, err := org.New("", "Acme Research", "")
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(c *Config) { c.Mailer = fake; c.Org = acme })
	if err := e.st.SetAdmin(context.Background(), 0, "ada", true); err != nil {
		t.Fatal(err)
	}
	return e, fake
}

func TestAdminOnlyForAdmins(t *testing.T) {
	e, fake := newAdminEnv(t)
	ada, bo := e.signedIn(e.ada), e.signedIn(e.bo)
	if w := ada.do("GET", "/admin", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Send invitation") {
		t.Fatalf("admin: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(ada.do("GET", "/", nil).Body.String(), `<a href="/admin">Admin</a>`) {
		t.Fatal("no Admin link for an admin")
	}
	if w := bo.do("GET", "/", nil); strings.Contains(w.Body.String(), "/admin") {
		t.Fatal("Admin link shown to a non-admin")
	}
	if w := bo.do("GET", "/admin", nil); w.Code != http.StatusNotFound {
		t.Fatalf("non-admin GET /admin: %d", w.Code)
	}
	for _, target := range []string{"/admin/invite", "/admin/people/ada/disable", "/admin/people/bo/admin"} {
		if w := bo.post(target, url.Values{"name": {"cy"}, "email": {"cy@example.com"}}); w.Code != http.StatusNotFound {
			t.Fatalf("non-admin POST %s: %d", target, w.Code)
		}
	}
	if w := e.anonymous().do("GET", "/admin", nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/signin" {
		t.Fatalf("anonymous: %d %q", w.Code, w.Header().Get("Location"))
	}
	if n := e.count(`SELECT COUNT(*) FROM people WHERE name = 'cy' OR is_admin = 1 AND name = 'bo' OR disabled = 1`); n != 0 {
		t.Fatalf("a refused request changed people: %d", n)
	}
	if len(fake.Sent()) != 0 {
		t.Fatal("mail sent")
	}
}

func TestAdminNeedsCSRFAndSameOrigin(t *testing.T) {
	e, _ := newAdminEnv(t)
	ada := e.signedIn(e.ada)
	form := url.Values{"name": {"cy"}, "email": {"cy@example.com"}}
	if w := ada.do("POST", "/admin/invite", form); w.Code != http.StatusForbidden {
		t.Fatalf("no CSRF token: %d", w.Code)
	}
	form.Set("csrf", ada.csrf())
	ada.origin = "https://evil.example.com"
	if w := ada.do("POST", "/admin/invite", form); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin: %d", w.Code)
	}
	if n := e.count(`SELECT COUNT(*) FROM people WHERE name = 'cy'`); n != 0 {
		t.Fatal("invited without a valid form")
	}
}

func TestAdminInvites(t *testing.T) {
	e, fake := newAdminEnv(t)
	ada := e.signedIn(e.ada)
	w := ada.post("/admin/invite", url.Values{"name": {"cy"}, "email": {" Cy@Example.com "}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/admin?done=invite" {
		t.Fatalf("invite: %d %q %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	m, ok := fake.Last()
	if !ok || m.To != "cy@example.com" || m.Subject != "Your invitation to Acme Research on Nōmiso" {
		t.Fatalf("mail = %+v", m)
	}
	for _, want := range []string{"ada invited you", "the Acme Research team", publicURL + "/signin\n", "ends on 17 Dec 2026 09:00 UTC"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("invitation lacks %q:\n%s", want, m.Text)
		}
	}
	if regexp.MustCompile(`\d{6}|t=`).MatchString(m.Text) {
		t.Errorf("invitation carries a code or token:\n%s", m.Text)
	}
	page := ada.do("GET", "/admin?done=invite", nil).Body.String()
	if !regexp.MustCompile(`<td>cy</td><td>cy@example.com</td><td>member</td><td>invited</td><td>never</td>`).MatchString(page) ||
		!strings.Contains(page, "Invitation sent.") || !strings.Contains(page, `action="/admin/people/cy/reinvite"`) {
		t.Fatalf("admin page:\n%s", page)
	}

	// Refused: bad input, a taken name.
	if w := ada.post("/admin/invite", url.Values{"name": {"Cy Two"}, "email": {"x@example.com"}}); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "Use a short name") {
		t.Fatalf("bad name: %d", w.Code)
	}
	if w := ada.post("/admin/invite", url.Values{"name": {"cy"}, "email": {"x@example.com"}}); w.Code != http.StatusConflict {
		t.Fatalf("taken: %d", w.Code)
	}

	// Mail fails: the person is still invited, and the admin is told.
	fake.Err = errors.New("smtp down")
	if w := ada.post("/admin/invite", url.Values{"name": {"dee"}, "email": {"dee@example.com"}}); w.Header().Get("Location") != "/admin?done=unsent" {
		t.Fatalf("unsent: %d %q", w.Code, w.Header().Get("Location"))
	}
	fake.Err = nil
	// An expired invitation shows, and can be sent again.
	if _, err := e.st.DB.Exec(`UPDATE people SET invite_expires = '2026-12-01T00:00:00.000Z' WHERE name = 'dee'`); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ada.do("GET", "/admin", nil).Body.String(), "<td>member</td><td>expired</td>") {
		t.Fatal("expired invitation not shown")
	}
	if w := ada.post("/admin/people/dee/reinvite", nil); w.Header().Get("Location") != "/admin?done=reinvite" {
		t.Fatalf("reinvite: %d %q", w.Code, w.Header().Get("Location"))
	}
	if m, _ := fake.Last(); m.To != "dee@example.com" {
		t.Fatalf("reinvite mail = %+v", m)
	}
	if w := ada.post("/admin/people/bo/reinvite", nil); w.Code != http.StatusConflict {
		t.Fatalf("reinvite someone signed in: %d", w.Code)
	}
	if got := e.count(`SELECT COUNT(*) FROM audit WHERE via = 'web' AND person_id = ? AND action IN ('person.invite', 'person.reinvite')`, e.ada.ID); got != 3 {
		t.Fatalf("audit rows = %d, want 3", got)
	}
	if strings.Contains(e.logText(), "@") {
		t.Fatalf("an address was logged: %s", e.logText())
	}
}

func TestAdminDisablesAndGrants(t *testing.T) {
	e, _ := newAdminEnv(t)
	ada, bo := e.signedIn(e.ada), e.signedIn(e.bo)
	if w := ada.post("/admin/people/ada/disable", nil); w.Code != http.StatusConflict {
		t.Fatalf("disable herself: %d", w.Code)
	}
	if w := ada.post("/admin/people/ada/unadmin", nil); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "last admin") {
		t.Fatalf("demote the last admin: %d", w.Code)
	}
	if w := ada.post("/admin/people/nobody/disable", nil); w.Code != http.StatusNotFound {
		t.Fatalf("unknown: %d", w.Code)
	}
	if w := ada.post("/admin/people/bo/explode", nil); w.Code != http.StatusNotFound {
		t.Fatalf("unknown action: %d", w.Code)
	}

	if w := ada.post("/admin/people/bo/disable", nil); w.Header().Get("Location") != "/admin?done=disable" {
		t.Fatalf("disable bo: %d %s", w.Code, w.Body)
	}
	if w := bo.do("GET", "/", nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/signin" {
		t.Fatalf("disabled bo's session still works: %d", w.Code)
	}
	if n := e.count(`SELECT COUNT(*) FROM credentials WHERE person_id = ? AND revoked = 0`, e.bo.ID); n != 0 {
		t.Fatalf("bo keeps %d live credentials", n)
	}
	if w := ada.post("/admin/people/bo/enable", nil); w.Header().Get("Location") != "/admin?done=enable" {
		t.Fatalf("enable bo: %d", w.Code)
	}
	if w := ada.post("/admin/people/bo/admin", nil); w.Header().Get("Location") != "/admin?done=admin" {
		t.Fatalf("grant bo: %d", w.Code)
	}
	bo = e.signedIn(e.bo) // enabling does not bring old sessions back
	if w := bo.do("GET", "/admin", nil); w.Code != 200 {
		t.Fatalf("new admin bo: %d", w.Code)
	}
	if w := bo.post("/admin/people/ada/unadmin", nil); w.Header().Get("Location") != "/admin?done=unadmin" {
		t.Fatalf("bo demotes ada: %d", w.Code)
	}
	if w := ada.do("GET", "/admin", nil); w.Code != http.StatusNotFound {
		t.Fatalf("demoted ada: %d", w.Code)
	}

	rows, err := e.st.DB.Query(`SELECT action, target, person_id FROM audit WHERE via = 'web' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var action, target string
		var who int64
		if err := rows.Scan(&action, &target, &who); err != nil {
			t.Fatal(err)
		}
		name := map[int64]string{e.ada.ID: "ada", e.bo.ID: "bo"}[who]
		got = append(got, name+" "+action+" "+target)
	}
	want := "ada person.disable bo|ada person.enable bo|ada person.admin bo|bo person.unadmin ada"
	if strings.Join(got, "|") != want {
		t.Fatalf("audit = %q, want %q", strings.Join(got, "|"), want)
	}
}

// With NOMISO_MAX_PEOPLE set, /admin shows the limit and refuses an
// invitation over it, saying how to free a place.
func TestAdminPeopleLimit(t *testing.T) {
	e, fake := newAdminEnv(t)
	ada := e.signedIn(e.ada)
	if page := ada.do("GET", "/admin", nil).Body.String(); !strings.Contains(page, "<td>2 enabled, invitations included; no limit</td>") {
		t.Fatalf("no limit not shown:\n%s", page)
	}
	e.st.SetMaxPeople(2)
	w := ada.post("/admin/invite", url.Values{"name": {"cy"}, "email": {"cy@example.com"}})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "reached its limit of people") ||
		!strings.Contains(w.Body.String(), "<td>2 enabled, invitations included, of at most 2; disabling someone frees a place</td>") {
		t.Fatalf("invite over the limit: %d\n%s", w.Code, w.Body)
	}
	if e.count(`SELECT COUNT(*) FROM people WHERE name = 'cy'`) != 0 || len(fake.Sent()) != 0 {
		t.Fatal("refused invitation was stored or sent")
	}
}
