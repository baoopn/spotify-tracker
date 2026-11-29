package alerts

import (
	"strings"

	"github.com/baoopn/spotify-tracker/internal/notify"
	"github.com/baoopn/spotify-tracker/internal/settings"
)

// DefaultInviteEmail is the invite email until the admin saves another.
var DefaultInviteEmail = settings.InviteEmail{
	Subject: "You're invited to listen along on {site}",
	Heading: "You're invited to listen along",
	Message: "Hear the music playing on {site}, in sync.\n" +
		"Use the button below and sign in with {email}. The invitation is for you only.",
	Button: "Listen along",
}

// maxInviteSubject keeps a subject with many {email} placeholders short.
const maxInviteSubject = 200

// InviteEmail is the listen-along invitation to email, from the admin's
// template. {email} and {site} are filled in once, so a value cannot add a
// placeholder; every value is plain text that notify escapes, and the subject
// stays on one header line. link is the button's URL.
func InviteEmail(t settings.InviteEmail, email, site, link string) notify.Email {
	if site == "" {
		site = "the site"
	}
	fill := strings.NewReplacer("{email}", email, "{site}", site).Replace
	e := notify.Email{
		Subject: cut(fill(t.Subject), maxInviteSubject),
		Tone:    notify.Info,
		Badge:   "Invitation",
		Title:   fill(t.Heading),
		Action:  &notify.Action{Label: fill(t.Button), URL: link},
		Note:    "If you did not expect this email, you can ignore it.",
		Reason:  "You got this because this address was invited to listen along.",
	}
	for _, line := range strings.Split(fill(t.Message), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			e.Paragraphs = append(e.Paragraphs, line)
		}
	}
	e.Preheader = e.Title
	if len(e.Paragraphs) > 0 {
		e.Preheader = cut(e.Paragraphs[0], 120)
	}
	return e
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
