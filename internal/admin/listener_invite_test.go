package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/baoopn/spotify-tracker/internal/notify"
	"github.com/baoopn/spotify-tracker/internal/settings"
	"github.com/baoopn/spotify-tracker/internal/store"
)

type sentMail struct {
	to    []string
	email notify.Email
}

type fakeMailer struct {
	usable   bool
	err      error
	sent     []sentMail
	deadline bool
	onSend   func()
}

func (m *fakeMailer) Usable(context.Context) bool { return m.usable }

func (m *fakeMailer) Send(ctx context.Context, to []string, e notify.Email) error {
	_, m.deadline = ctx.Deadline()
	m.sent = append(m.sent, sentMail{to, e})
	if m.onSend != nil {
		m.onSend()
	}
	return m.err
}

func (m *fakeMailer) Brand() notify.Brand {
	b, _ := notify.NewBrand("https://listening.example.com", "")
	return b
}

type fakeInviteEmails struct {
	saved *settings.InviteEmail
	err   error
}

func (f *fakeInviteEmails) InviteEmail(context.Context) (settings.InviteEmail, error) {
	if f.err != nil {
		return settings.InviteEmail{}, f.err
	}
	if f.saved == nil {
		return settings.InviteEmail{}, settings.ErrNotFound
	}
	return *f.saved, nil
}

func (f *fakeInviteEmails) SaveInviteEmail(_ context.Context, _ string, v settings.InviteEmail) error {
	f.saved = &v
	return f.err
}

func (f *fakeInviteEmails) DeleteInviteEmail(context.Context) error {
	f.saved = nil
	return f.err
}

type inviteHarness struct {
	*listenersHarness
	mail  *fakeMailer
	tmpl  *fakeInviteEmails
	links *fakeLinks
	logs  *bytes.Buffer
}

// newInviteHarness is newListenersHarness with a working mailer, the invite
// template and links, and captured logs.
func newInviteHarness() *inviteHarness {
	h := &inviteHarness{listenersHarness: newListenersHarness(), mail: &fakeMailer{usable: true}, tmpl: &fakeInviteEmails{},
		links: &fakeLinks{}, logs: &bytes.Buffer{}}
	api := &API{Deps: Deps{Log: slog.New(slog.NewTextHandler(h.logs, nil)),
		Listen: ListenInfo{Enabled: true, URL: "https://listening.example.com/listen"}},
		listeners: h.db, clerkInv: h.clerk, auditor: h.audit, requests: h.reqs, mailer: h.mail, inviteEmails: h.tmpl, links: h.links}
	r := chi.NewRouter()
	r.Use(asUser(User{ID: "admin_1", Email: "admin@example.com"}))
	r.Route("/admin/api", api.mountListeners)
	h.router = r
	return h
}

func (h *inviteHarness) lastAudit() auditCall { return h.audit.calls[len(h.audit.calls)-1] }

func TestInviteOverSMTP(t *testing.T) {
	h := newInviteHarness()
	code, out := h.do(t, "POST", "/admin/api/listeners", `{"email":"ann@example.com"}`)
	if code != 201 || string(out["email_via"]) != `"smtp"` || string(out["invitation_sent"]) != "true" {
		t.Fatalf("invite = %d %s", code, out)
	}
	if len(h.clerk.notified) != 1 || h.clerk.notified[0] || len(h.clerk.revoked) != 0 {
		t.Errorf("clerk = %+v", h.clerk)
	}
	m := h.mail.sent[0]
	if len(m.to) != 1 || m.to[0] != "ann@example.com" || m.email.Action.URL != inviteLink(1) || !h.mail.deadline ||
		m.email.Subject != "You're invited to listen along on listening.example.com" {
		t.Errorf("mail = %+v", m)
	}
	// The invitation URL signs people in: never in responses, logs or audits.
	h.mail.err = errors.New("smtp down")
	_, out = h.do(t, "POST", "/admin/api/listeners", `{"email":"bob@example.com"}`)
	raw, _ := json.Marshal(out)
	audits, _ := json.Marshal(h.audit.calls[0].detail)
	if all := string(raw) + h.logs.String() + string(audits); strings.Contains(all, "ticket") || strings.Contains(all, "secret") {
		t.Errorf("invitation URL leaked: %s", all)
	}
}

func TestInviteFallsBackToClerk(t *testing.T) {
	for name, mut := range map[string]func(*inviteHarness){
		"send fails": func(h *inviteHarness) { h.mail.err = errors.New("smtp: 550") },
		"no link":    func(h *inviteHarness) { h.clerk.noLink = true },
		"no setting": func(h *inviteHarness) { h.tmpl.err = errors.New("db down") },
	} {
		h := newInviteHarness()
		mut(h)
		code, out := h.do(t, "POST", "/admin/api/listeners", `{"email":"ann@example.com"}`)
		if code != 201 || string(out["email_via"]) != `"clerk"` {
			t.Fatalf("%s = %d %s", name, code, out)
		}
		if len(h.clerk.notified) != 2 || h.clerk.notified[0] || !h.clerk.notified[1] || strings.Join(h.clerk.revoked, ",") != "inv_1" ||
			*h.db.rows[0].ClerkInvitationID != "inv_2" {
			t.Errorf("%s: clerk %+v row %+v", name, h.clerk, h.db.rows[0])
		}
	}
	// SMTP is off: Clerk's email at once.
	h := newInviteHarness()
	h.mail.usable = false
	_, out := h.do(t, "POST", "/admin/api/listeners", `{"email":"ann@example.com"}`)
	if string(out["email_via"]) != `"clerk"` || len(h.clerk.notified) != 1 || !h.clerk.notified[0] || len(h.mail.sent) != 0 {
		t.Errorf("smtp off = %s %+v", out, h.clerk)
	}
}

func TestInviteExistingAccountEmail(t *testing.T) {
	for _, c := range []struct {
		usable bool
		err    error
		via    string
	}{{true, nil, `"smtp"`}, {true, errors.New("down"), `"none"`}, {false, nil, `"none"`}} {
		h := newInviteHarness()
		h.mail.usable, h.mail.err = c.usable, c.err
		h.clerk.users["bob@example.com"] = "user_b"
		code, out := h.do(t, "POST", "/admin/api/listeners", `{"email":"bob@example.com"}`)
		if code != 201 || string(out["email_via"]) != c.via || string(out["invitation_sent"]) != "false" || len(h.clerk.invites) != 0 {
			t.Errorf("%+v = %d %s", c, code, out)
		}
		if c.usable && h.mail.sent[0].email.Action.URL != "https://listening.example.com/listen" {
			t.Errorf("link = %s", h.mail.sent[0].email.Action.URL)
		}
	}
}

func TestResendAndRequestEmailVia(t *testing.T) {
	h := newInviteHarness()
	h.do(t, "POST", "/admin/api/listeners", `{"email":"ann@example.com"}`)
	if code, out := h.do(t, "POST", "/admin/api/listeners/1/resend", ``); code != 200 || string(out["email_via"]) != `"smtp"` ||
		h.mail.sent[1].email.Action.URL != inviteLink(2) {
		t.Errorf("resend = %d %s", code, out)
	}
	// A claim changed the email while the invitation was sent: it is undone.
	h.db.beforeSet = func() { h.db.rows[0].Email = "other@example.com" }
	if code, out := h.do(t, "POST", "/admin/api/listeners/1/resend", ``); code != 409 || errCode(t, out) != "not_pending" ||
		h.clerk.revoked[len(h.clerk.revoked)-1] != "inv_3" {
		t.Errorf("raced resend = %d %s %v", code, out, h.clerk.revoked)
	}
	h.db.beforeSet = nil

	h.reqs.rows = []store.ListenRequest{{ID: 1, Email: "new@example.com", Status: store.RequestPending},
		{ID: 2, Email: "new@example.com", Status: store.RequestPending}}
	if code, out := h.do(t, "POST", "/admin/api/listeners/requests/1/invite", ``); code != 201 || string(out["email_via"]) != `"smtp"` {
		t.Errorf("request = %d %s", code, out)
	}
	if code, out := h.do(t, "POST", "/admin/api/listeners/requests/2/invite", ``); code != 200 || string(out["email_via"]) != `"none"` {
		t.Errorf("already a listener = %d %s", code, out)
	}
}

func revokedRow(id int64, email string, user *string, accepted bool) store.Listener {
	now := time.Now()
	l := store.Listener{ID: id, Email: email, Status: store.ListenerRevoked, ClerkUserID: user, RevokedAt: &now, InvitedBy: "a"}
	if accepted {
		l.AcceptedAt = &now
	}
	return l
}

func strPtr(s string) *string { return &s }

func TestRegrantActive(t *testing.T) {
	h := newInviteHarness()
	h.db.rows = []store.Listener{revokedRow(1, "ann@example.com", strPtr("user_a"), true)}
	h.clerk.roles["user_a"] = ""
	code, out := h.do(t, "POST", "/admin/api/listeners/1/regrant", ``)
	v := view(t, out["data"])
	if code != 200 || v.Status != "active" || v.ID != 1 || v.AcceptedAt == nil || v.RevokedAt != nil ||
		string(out["invitation_sent"]) != "false" || string(out["email_via"]) != `"none"` {
		t.Fatalf("regrant = %d %s", code, out)
	}
	if strings.Join(h.clerk.setRoles, ",") != "user_a=listener" || len(h.clerk.invites) != 0 || len(h.mail.sent) != 0 {
		t.Errorf("clerk %+v, mails %d", h.clerk, len(h.mail.sent))
	}
	if a := h.lastAudit(); a.action != "listener.regranted" || a.detail["email"] != "ann@example.com" || a.detail["id"] != float64(1) {
		t.Errorf("audit = %+v", a)
	}
	if code, out := h.do(t, "POST", "/admin/api/listeners/1/regrant", ``); code != 409 || errCode(t, out) != "not_revoked" {
		t.Errorf("again = %d %s", code, out)
	}
	if code, out := h.do(t, "POST", "/admin/api/listeners/9/regrant", ``); code != 404 || errCode(t, out) != "not_found" {
		t.Errorf("unknown = %d %s", code, out)
	}
	// An account with a role keeps it.
	h.db.rows = []store.Listener{revokedRow(2, "root@example.com", strPtr("user_r"), true)}
	h.clerk.roles["user_r"], h.clerk.setRoles = "editor", nil
	if code, _ := h.do(t, "POST", "/admin/api/listeners/2/regrant", ``); code != 200 || len(h.clerk.setRoles) != 0 {
		t.Errorf("role touched: %v", h.clerk.setRoles)
	}
}

func TestRegrantInvited(t *testing.T) {
	// Clerk no longer has the account: a fresh invitation.
	h := newInviteHarness()
	h.db.rows = []store.Listener{revokedRow(1, "ann@example.com", strPtr("user_gone"), true)}
	code, out := h.do(t, "POST", "/admin/api/listeners/1/regrant", ``)
	v := view(t, out["data"])
	if code != 200 || v.Status != "invited" || v.ClerkUserID != nil || v.AcceptedAt != nil ||
		string(out["invitation_sent"]) != "true" || string(out["email_via"]) != `"smtp"` {
		t.Fatalf("gone account = %d %s", code, out)
	}
	// Never accepted, but the account is there: invited again, no invitation.
	h.db.rows = []store.Listener{revokedRow(2, "bob@example.com", strPtr("user_b"), false)}
	h.clerk.roles["user_b"] = ""
	code, out = h.do(t, "POST", "/admin/api/listeners/2/regrant", ``)
	v = view(t, out["data"])
	if code != 200 || v.Status != "invited" || *v.ClerkUserID != "user_b" || string(out["invitation_sent"]) != "false" ||
		string(out["email_via"]) != `"smtp"` {
		t.Errorf("never accepted = %d %s", code, out)
	}
	// A different account has the email now: bound like an invite, not active.
	h.db.rows = []store.Listener{revokedRow(3, "cy@example.com", strPtr("user_gone"), true)}
	h.clerk.users["cy@example.com"] = "user_c2"
	code, out = h.do(t, "POST", "/admin/api/listeners/3/regrant", ``)
	if v = view(t, out["data"]); code != 200 || v.Status != "invited" || *v.ClerkUserID != "user_c2" || v.AcceptedAt != nil {
		t.Errorf("new account = %d %s", code, out)
	}
}

func TestRegrantConflictsUndo(t *testing.T) {
	// A live row has the email or the Clerk user: refused before Clerk.
	for _, live := range []store.Listener{
		{ID: 2, Email: "ann@example.com", Status: store.ListenerInvited},
		{ID: 2, Email: "ann2@example.com", Status: store.ListenerActive, ClerkUserID: strPtr("user_a")},
	} {
		h := newInviteHarness()
		h.db.rows = []store.Listener{revokedRow(1, "ann@example.com", strPtr("user_a"), true), live}
		h.clerk.roles["user_a"] = ""
		if code, out := h.do(t, "POST", "/admin/api/listeners/1/regrant", ``); code != 409 || errCode(t, out) != "listener_exists" ||
			len(h.clerk.setRoles) != 0 {
			t.Errorf("live row = %d %s", code, out)
		}
	}
	// The race: undone.
	h := newInviteHarness()
	h.db.rows = []store.Listener{revokedRow(1, "ann@example.com", strPtr("user_a"), true), revokedRow(2, "bob@example.com", nil, false)}
	h.clerk.roles["user_a"] = ""
	h.db.beforeRegrant = func() {
		_, _ = h.db.CreateListener(context.Background(), store.NewListener{Email: "ann@example.com"})
		_, _ = h.db.CreateListener(context.Background(), store.NewListener{Email: "bob@example.com"})
	}
	if code, out := h.do(t, "POST", "/admin/api/listeners/1/regrant", ``); code != 409 || errCode(t, out) != "listener_exists" ||
		strings.Join(h.clerk.setRoles, ",") != "user_a=listener,user_a=<nil>" {
		t.Errorf("raced = %d %s %v", code, out, h.clerk.setRoles)
	}
	h.db.rows = h.db.rows[:2]
	if code, out := h.do(t, "POST", "/admin/api/listeners/2/regrant", ``); code != 409 || errCode(t, out) != "listener_exists" ||
		strings.Join(h.clerk.revoked, ",") != "inv_1" {
		t.Errorf("raced invitation = %d %s %v", code, out, h.clerk.revoked)
	}
	// Clerk failures change nothing.
	h = newInviteHarness()
	h.db.rows = []store.Listener{revokedRow(1, "ann@example.com", strPtr("user_a"), true)}
	h.clerk.roleErr = errors.New("down")
	if code, out := h.do(t, "POST", "/admin/api/listeners/1/regrant", ``); code != 503 || errCode(t, out) != "clerk_unavailable" ||
		h.db.rows[0].Status != store.ListenerRevoked || len(h.audit.calls) != 0 {
		t.Errorf("clerk down = %d %s", code, out)
	}
}
