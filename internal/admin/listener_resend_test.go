package admin

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/baoopn/spotify-tracker/internal/store"
)

// Someone who has an account by now gets no invitation (it could overwrite
// their metadata): the role when they have none, and the plain link.
func TestResendToAccount(t *testing.T) {
	for _, c := range []struct{ role, want string }{{"", "user_a=listener"}, {"admin", ""}, {"editor", ""}} {
		h := newInviteHarness()
		inv := "inv_0"
		h.db.rows = []store.Listener{{ID: 1, Email: "ann@example.com", Status: store.ListenerInvited, ClerkInvitationID: &inv, ViaLink: true}}
		h.clerk.users["ann@example.com"], h.clerk.roles["user_a"] = "user_a", c.role
		code, out := h.do(t, "POST", "/admin/api/listeners/1/resend", ``)
		if code != 200 || string(out["email_via"]) != `"smtp"` || !view(t, out["data"]).HasAccount {
			t.Fatalf("resend = %d %s", code, out)
		}
		if len(h.clerk.invites) != 0 || strings.Join(h.clerk.setRoles, ",") != c.want || strings.Join(h.clerk.revoked, ",") != "inv_0" {
			t.Errorf("%q: clerk %+v", c.role, h.clerk)
		}
		if h.mail.sent[0].email.Action.URL != "https://listening.example.com/listen" || h.db.rows[0].ViaLink {
			t.Errorf("mail %+v, row %+v", h.mail.sent[0], h.db.rows[0])
		}
		if h.lastAudit().action != "listener.resent" {
			t.Errorf("audit = %+v", h.lastAudit())
		}
	}
	// The row changed meanwhile, or the account is taken: the role is undone.
	h := newInviteHarness()
	user := "user_a"
	h.db.rows = []store.Listener{{ID: 1, Email: "ann@example.com", Status: store.ListenerInvited},
		{ID: 2, Email: "x@example.com", Status: store.ListenerActive, ClerkUserID: &user}}
	h.clerk.users["ann@example.com"] = user
	if code, out := h.do(t, "POST", "/admin/api/listeners/1/resend", ``); code != 409 || errCode(t, out) != "listener_exists" ||
		strings.Join(h.clerk.setRoles, ",") != "user_a=listener,user_a=<nil>" || len(h.mail.sent) != 0 {
		t.Errorf("taken = %d %s %v", code, out, h.clerk.setRoles)
	}
	h.clerk.findErr = errors.New("down")
	if code, out := h.do(t, "POST", "/admin/api/listeners/1/resend", ``); code != 503 || errCode(t, out) != "clerk_unavailable" {
		t.Errorf("clerk down = %d %s", code, out)
	}
}

// Resend never lets a revoked person in with an address from a link.
func TestResendRevokedPerson(t *testing.T) {
	user := "user_gone"
	for _, rows := range [][]store.Listener{
		{{ID: 1, Email: "new@example.com", Status: store.ListenerInvited, ViaLink: true}, revokedRow(2, "gone@example.com", &user, true)},
		{{ID: 1, Email: "new@example.com", Status: store.ListenerInvited, ViaLink: true}, revokedRow(2, "new@example.com", nil, false)},
	} {
		h := newInviteHarness()
		h.db.rows = rows
		h.clerk.users["new@example.com"] = user
		if code, out := h.do(t, "POST", "/admin/api/listeners/1/resend", ``); code != 409 || errCode(t, out) != "was_revoked" ||
			len(h.clerk.setRoles)+len(h.clerk.invites)+len(h.mail.sent) != 0 {
			t.Errorf("resend = %d %s", code, out)
		}
		// The admin's own invite of a revoked email stays possible.
		h.db.rows[0].ViaLink = false
		if code, _ := h.do(t, "POST", "/admin/api/listeners/1/resend", ``); code != 200 {
			t.Errorf("own invite = %d", code)
		}
	}
}

// At most one invitation is alive, also when SMTP fails without saying
// whether the mail arrived.
func TestOneLiveInvitation(t *testing.T) {
	h := newInviteHarness()
	h.mail.err, h.clerk.revokeErr = errors.New("read: timeout"), errors.New("clerk down")
	code, out := h.do(t, "POST", "/admin/api/listeners", `{"email":"ann@example.com"}`)
	if code != 201 || string(out["email_via"]) != `"none"` || string(out["invitation_sent"]) != "false" || len(h.clerk.invites) != 1 ||
		*h.db.rows[0].ClerkInvitationID != "inv_1" {
		t.Errorf("invite = %d %s, %d invitations", code, out, len(h.clerk.invites))
	}
	// Resend makes no second one while the first cannot be revoked.
	if code, out := h.do(t, "POST", "/admin/api/listeners/1/resend", ``); code != 503 || errCode(t, out) != "clerk_unavailable" ||
		len(h.clerk.invites) != 1 || *h.db.rows[0].ClerkInvitationID != "inv_1" {
		t.Errorf("resend = %d %s", code, out)
	}
	h.mail.err, h.clerk.revokeErr = nil, nil
	if code, out := h.do(t, "POST", "/admin/api/listeners/1/resend", ``); code != 200 || string(out["email_via"]) != `"smtp"` ||
		*h.db.rows[0].ClerkInvitationID != "inv_2" {
		t.Errorf("later resend = %d %s", code, out)
	}
}

// A link that cannot go on the button is never mailed without it.
func TestInviteUnsafeLink(t *testing.T) {
	h := newInviteHarness()
	h.clerk.link = "javascript:alert(1)"
	_, out := h.do(t, "POST", "/admin/api/listeners", `{"email":"ann@example.com"}`)
	if string(out["email_via"]) != `"clerk"` || len(h.mail.sent) != 0 || len(h.clerk.revoked) != 1 {
		t.Errorf("unsafe = %s, mails %d", out, len(h.mail.sent))
	}
}

// The admin's browser leaves while the mail goes out: the row is stored.
func TestInviteFinishesWithoutAdmin(t *testing.T) {
	h := newInviteHarness()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.mail.onSend = cancel
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/admin/api/listeners", strings.NewReader(`{"email":"ann@example.com"}`)).WithContext(ctx))
	if len(h.db.rows) != 1 || h.db.rows[0].ClerkInvitationID == nil || len(h.clerk.revoked) != 0 || len(h.audit.calls) != 1 {
		t.Errorf("rows %+v, revoked %v, audits %d", h.db.rows, h.clerk.revoked, len(h.audit.calls))
	}
}
