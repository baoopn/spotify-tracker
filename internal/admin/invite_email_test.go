package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/baoopn/spotify-tracker/internal/settings"
)

const tmplPath = "/admin/api/listeners/email-template"

func TestInviteEmailTemplate(t *testing.T) {
	h := newInviteHarness()
	code, out := h.do(t, "GET", tmplPath, ``)
	if code != 200 || string(out["is_default"]) != "true" || string(out["smtp_configured"]) != "true" || len(out) != 6 ||
		string(out["button"]) != `"Listen along"` {
		t.Fatalf("default = %d %s", code, out)
	}
	code, out = h.do(t, "PUT", tmplPath, `{"subject":"Hi {email}\r\nBcc: x@example.com","heading":"Welcome to {site}","message":"One\r\n\u0000Two","button":" Go "}`)
	if code != 200 || string(out["is_default"]) != "false" {
		t.Fatalf("put = %d %s", code, out)
	}
	want := settings.InviteEmail{Subject: "Hi {email} Bcc: x@example.com", Heading: "Welcome to {site}", Message: "One\nTwo", Button: "Go"}
	if *h.tmpl.saved != want {
		t.Errorf("saved = %+v", *h.tmpl.saved)
	}
	if h.lastAudit().action != "settings.invite_email.updated" {
		t.Errorf("audit = %+v", h.lastAudit())
	}
	// The saved template is used.
	h.do(t, "POST", "/admin/api/listeners", `{"email":"ann@example.com"}`)
	if e := h.mail.sent[0].email; e.Subject != "Hi ann@example.com Bcc: x@example.com" || e.Title != "Welcome to listening.example.com" ||
		strings.Join(e.Paragraphs, "|") != "One|Two" || e.Action.Label != "Go" {
		t.Errorf("email = %+v", e)
	}
	h.mail.usable = false
	code, out = h.do(t, "DELETE", tmplPath, ``)
	if code != 200 || string(out["is_default"]) != "true" || string(out["smtp_configured"]) != "false" || h.lastAudit().action != "settings.invite_email.reset" {
		t.Errorf("reset = %d %s", code, out)
	}
	h.tmpl.err = errors.New("db")
	if code, _ := h.do(t, "GET", tmplPath, ``); code != 500 {
		t.Errorf("db error = %d", code)
	}
}

func TestInviteEmailValidation(t *testing.T) {
	h := newInviteHarness()
	body := func(k, v string) string {
		m := map[string]string{"subject": "s", "heading": "h", "message": "m", "button": "b"}
		m[k] = v
		raw, _ := json.Marshal(m)
		return string(raw)
	}
	for _, c := range []struct{ field, value string }{
		{"subject", strings.Repeat("é", 121)}, {"subject", " \u0000 "}, {"heading", strings.Repeat("a", 121)},
		{"message", strings.Repeat("a", 2001)}, {"button", strings.Repeat("a", 41)}, {"button", ""},
		{"message", "Hi {name}"}, {"subject", "{Email}"}, {"heading", "{}"}, {"button", "{ email }"}, {"message", "{{link}}"},
	} {
		for _, req := range [][2]string{{"PUT", tmplPath}, {"POST", tmplPath + "/preview"}} {
			code, out := h.do(t, req[0], req[1], body(c.field, c.value))
			var e apiError
			_ = json.Unmarshal(out["error"], &e)
			if code != 422 || len(e.Fields) != 1 || e.Fields[c.field] == "" {
				t.Errorf("%s %s=%.20q: %d %+v", req[0], c.field, c.value, code, e)
			}
		}
	}
	if code, _ := h.do(t, "POST", tmplPath+"/test", body("message", "Hi {name}")); code != 422 {
		t.Errorf("test = %d", code)
	}
	if h.tmpl.saved != nil || len(h.mail.sent) != 0 {
		t.Error("an invalid template was saved or sent")
	}
	for _, c := range []struct{ field, value string }{
		{"subject", strings.Repeat("é", 120)}, {"message", strings.Repeat("a", 2000)}, {"message", "a } b { c"},
	} {
		if code, out := h.do(t, "POST", tmplPath+"/preview", body(c.field, c.value)); code != 200 {
			t.Errorf("%s: %d %s", c.field, code, out)
		}
	}
}

func TestInviteEmailPreview(t *testing.T) {
	h := newInviteHarness()
	code, out := h.do(t, "POST", tmplPath+"/preview",
		`{"subject":"For {email}","heading":"<script>x</script>","message":"a & <b>\n{site}","button":"\"><img src=x>"}`)
	if code != 200 || len(out) != 3 {
		t.Fatalf("preview = %d %v", code, out)
	}
	var html, text, subject string
	_ = json.Unmarshal(out["html"], &html)
	_ = json.Unmarshal(out["text"], &text)
	_ = json.Unmarshal(out["subject"], &subject)
	if subject != "For guest@example.com" || !strings.Contains(html, exampleInviteLink) || !strings.Contains(text, exampleInviteLink) {
		t.Errorf("preview = %q %s", subject, text)
	}
	if strings.Contains(html, "<script>x") || strings.Contains(html, "<img src=x") || strings.Contains(html, "<b>") {
		t.Error("the template was not escaped")
	}
	// An invitee is not an alert recipient: no link to the admin.
	if strings.Contains(html, "alert recipient") || strings.Contains(html, "/admin") || strings.Contains(text, "/admin") {
		t.Error("the footer is for alert recipients")
	}
	if h.tmpl.saved != nil || len(h.audit.calls) != 0 || len(h.mail.sent) != 0 {
		t.Error("a preview saved, audited or sent something")
	}
}

func TestInviteEmailTest(t *testing.T) {
	h := newInviteHarness()
	code, out := h.do(t, "POST", tmplPath+"/test", `{"subject":"Try","heading":"h","message":"m","button":"b"}`)
	if code != 200 || string(out["ok"]) != "true" || len(h.mail.sent) != 1 {
		t.Fatalf("test = %d %s", code, out)
	}
	if m := h.mail.sent[0]; len(m.to) != 1 || m.to[0] != "admin@example.com" || m.email.Subject != "Try" || m.email.Action.URL != exampleInviteLink {
		t.Errorf("mail = %+v", m)
	}
	if a := h.lastAudit(); a.action != "settings.invite_email.tested" || a.detail["ok"] != true {
		t.Errorf("audit = %+v", a)
	}
	// No way to name another recipient.
	for _, b := range []string{`{"to":"eve@example.com"}`, `{"subject":"s","heading":"h","message":"m","button":"b","email":"eve@example.com"}`} {
		if code, _ := h.do(t, "POST", tmplPath+"/test", b); code != 400 {
			t.Errorf("%s = %d", b, code)
		}
	}
	// No body: the saved template.
	if code, _ := h.do(t, "POST", tmplPath+"/test", ``); code != 200 || len(h.mail.sent) != 2 ||
		!strings.HasPrefix(h.mail.sent[1].email.Subject, "You're invited") {
		t.Errorf("saved = %d %+v", code, h.mail.sent)
	}
	h.mail.err = errors.New("550 refused")
	if code, out := h.do(t, "POST", tmplPath+"/test", ``); code != 200 || string(out["ok"]) != "false" || !strings.Contains(string(out["error"]), "550") {
		t.Errorf("failed = %d %s", code, out)
	}
	h.mail.usable = false
	if _, out := h.do(t, "POST", tmplPath+"/test", ``); string(out["ok"]) != "false" || len(h.mail.sent) != 3 {
		t.Errorf("no smtp = %s", out)
	}
	for range inviteTestsPerHour {
		code, out = h.do(t, "POST", tmplPath+"/test", ``)
	}
	if code != 429 || errCode(t, out) != "rate_limited" {
		t.Errorf("limit = %d %s", code, out)
	}
}

func TestInviteEmailTestNeedsOwnEmail(t *testing.T) {
	m := &fakeMailer{usable: true}
	r := chi.NewRouter()
	r.Use(asUser(User{ID: "admin_2"}))
	r.Route("/admin/api", (&API{mailer: m, inviteEmails: &fakeInviteEmails{}, auditor: &fakeAuditor{}}).mountInviteEmail)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, tmplPath+"/test", nil))
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "no_email") || len(m.sent) != 0 {
		t.Errorf("no email = %d %s", rec.Code, rec.Body)
	}
}
