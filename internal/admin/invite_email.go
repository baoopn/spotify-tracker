package admin

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/httprate"

	"github.com/baoopn/spotify-tracker/internal/alerts"
	"github.com/baoopn/spotify-tracker/internal/listen"
	"github.com/baoopn/spotify-tracker/internal/notify"
	"github.com/baoopn/spotify-tracker/internal/settings"
)

// inviteEmailStore keeps the invite email template (implemented by
// *settings.Store).
type inviteEmailStore interface {
	InviteEmail(ctx context.Context) (settings.InviteEmail, error)
	SaveInviteEmail(ctx context.Context, actor string, v settings.InviteEmail) error
	DeleteInviteEmail(ctx context.Context) error
}

const (
	// inviteTestsPerHour limits test emails per admin.
	inviteTestsPerHour = 10
	// exampleInviteLink stands in for the personal link in previews and tests.
	exampleInviteLink  = "https://example.com/listen"
	exampleInviteEmail = "guest@example.com"
)

func (a *API) inviteEmailDB() inviteEmailStore {
	if a.inviteEmails != nil {
		return a.inviteEmails
	}
	return a.Settings
}

// mountInviteEmail registers the invite email template routes (never in
// ReadOnlyHandler).
func (a *API) mountInviteEmail(r chi.Router) {
	r.Get("/listeners/email-template", a.getInviteEmail)
	r.Put("/listeners/email-template", a.putInviteEmail)
	r.Delete("/listeners/email-template", a.resetInviteEmail)
	r.Post("/listeners/email-template/preview", a.previewInviteEmail)
	limit := httprate.LimitBy(inviteTestsPerHour, time.Hour,
		func(r *http.Request) (string, error) {
			u, _ := UserFrom(r.Context())
			return "invite-test:" + u.ID, nil
		},
		httprate.WithLimitHandler(func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusTooManyRequests, "rate_limited", "too many test emails; try again later")
		}))
	r.With(limit).Post("/listeners/email-template/test", a.testInviteEmail)
}

// loadInviteEmail is the saved template, or the default (custom is false).
func (a *API) loadInviteEmail(ctx context.Context) (t settings.InviteEmail, custom bool, err error) {
	t, err = a.inviteEmailDB().InviteEmail(ctx)
	if errors.Is(err, settings.ErrNotFound) {
		return alerts.DefaultInviteEmail, false, nil
	}
	return t, err == nil, err
}

type inviteEmailView struct {
	settings.InviteEmail
	IsDefault      bool `json:"is_default"`
	SMTPConfigured bool `json:"smtp_configured"`
}

func (a *API) writeInviteEmail(w http.ResponseWriter, r *http.Request) {
	t, custom, err := a.loadInviteEmail(r.Context())
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, inviteEmailView{InviteEmail: t, IsDefault: !custom, SMTPConfigured: a.mailUsable(r.Context())})
}

func (a *API) getInviteEmail(w http.ResponseWriter, r *http.Request) { a.writeInviteEmail(w, r) }

// placeholder matches anything that looks like a placeholder.
var placeholder = regexp.MustCompile(`\{[^{}]*\}`)

// cleanInviteEmail trims and checks a submitted template.
func cleanInviteEmail(in settings.InviteEmail) (settings.InviteEmail, map[string]string) {
	out := settings.InviteEmail{Subject: listen.CleanText(in.Subject, false), Heading: listen.CleanText(in.Heading, false),
		Message: listen.CleanText(in.Message, true), Button: listen.CleanText(in.Button, false)}
	fields := map[string]string{}
	for _, f := range []struct {
		name, value string
		max         int
	}{{"subject", out.Subject, 120}, {"heading", out.Heading, 120}, {"message", out.Message, 2000}, {"button", out.Button, 40}} {
		if n := utf8.RuneCountInString(f.value); n < 1 || n > f.max {
			fields[f.name] = "must be 1 to " + strconv.Itoa(f.max) + " characters"
			continue
		}
		for _, p := range placeholder.FindAllString(f.value, -1) {
			if p != "{email}" && p != "{site}" {
				fields[f.name] = "unknown placeholder; only {email} and {site} can be used"
			}
		}
	}
	return out, fields
}

// decodeInviteEmail reads and checks the template in the body; false has
// written the error.
func decodeInviteEmail(w http.ResponseWriter, r *http.Request) (settings.InviteEmail, bool) {
	var in settings.InviteEmail
	if err := decode(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return in, false
	}
	t, fields := cleanInviteEmail(in)
	if len(fields) > 0 {
		writeValidation(w, fields)
		return t, false
	}
	return t, true
}

func (a *API) putInviteEmail(w http.ResponseWriter, r *http.Request) {
	t, ok := decodeInviteEmail(w, r)
	if !ok {
		return
	}
	if err := a.inviteEmailDB().SaveInviteEmail(r.Context(), actorEmail(r), t); err != nil {
		a.internal(w, r, err)
		return
	}
	a.audit(r, "settings.invite_email.updated", map[string]any{"subject": t.Subject})
	a.writeInviteEmail(w, r)
}

func (a *API) resetInviteEmail(w http.ResponseWriter, r *http.Request) {
	if err := a.inviteEmailDB().DeleteInviteEmail(r.Context()); err != nil {
		a.internal(w, r, err)
		return
	}
	a.audit(r, "settings.invite_email.reset", map[string]any{})
	a.writeInviteEmail(w, r)
}

// previewInviteEmail renders unsaved values with sample data and a dummy
// link.
func (a *API) previewInviteEmail(w http.ResponseWriter, r *http.Request) {
	t, ok := decodeInviteEmail(w, r)
	if !ok {
		return
	}
	var b notify.Brand
	if m := a.inviteMail(); m != nil {
		b = m.Brand()
	}
	e := inviteEmail(t, exampleInviteEmail, exampleInviteLink, b)
	text, html, err := e.Render(b)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"subject": e.Subject, "html": html, "text": text})
}

// testInviteEmail sends the template (the body's unsaved values, or the saved
// one for an empty body) to the signed-in admin only. There is no way to name
// another recipient.
func (a *API) testInviteEmail(w http.ResponseWriter, r *http.Request) {
	var t settings.InviteEmail
	if r.ContentLength != 0 {
		var ok bool
		if t, ok = decodeInviteEmail(w, r); !ok {
			return
		}
	} else {
		var err error
		if t, _, err = a.loadInviteEmail(r.Context()); err != nil {
			a.internal(w, r, err)
			return
		}
	}
	to, ok := validEmail(actorEmail(r))
	if !ok {
		writeError(w, http.StatusConflict, "no_email", "your account has no email address")
		return
	}
	err := errors.New("SMTP is not set up (host and sender)")
	if a.mailUsable(r.Context()) {
		ctx, cancel := context.WithTimeout(r.Context(), inviteSendTimeout)
		defer cancel()
		m := a.inviteMail()
		err = m.Send(ctx, []string{to}, inviteEmail(t, to, exampleInviteLink, m.Brand()))
	}
	a.audit(r, "settings.invite_email.tested", map[string]any{"ok": err == nil})
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
