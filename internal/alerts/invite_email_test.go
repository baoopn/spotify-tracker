package alerts

import (
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/baoopn/spotify-tracker/internal/notify"
	"github.com/baoopn/spotify-tracker/internal/settings"
)

func TestInviteEmailPlaceholders(t *testing.T) {
	tpl := settings.InviteEmail{Subject: "{email} on {site}", Heading: "{site}", Message: "Hi {email}\n\n  \nBye {site}", Button: "{site}"}
	// A value that looks like a placeholder stays as it is.
	e := InviteEmail(tpl, "{site}@example.com", "listening.example.com", "https://clerk.example.com/t?x=1&y=2")
	if e.Subject != "{site}@example.com on listening.example.com" || e.Title != "listening.example.com" ||
		strings.Join(e.Paragraphs, "|") != "Hi {site}@example.com|Bye listening.example.com" || e.Action.Label != "listening.example.com" {
		t.Errorf("email = %+v", e)
	}
	if e := InviteEmail(tpl, "a@example.com", "", "https://x.example.com"); e.Title != "the site" {
		t.Errorf("no site = %q", e.Title)
	}
	long := InviteEmail(settings.InviteEmail{Subject: strings.Repeat("{email}", 17)}, strings.Repeat("a", 200)+"@example.com", "s", "")
	if len([]rune(long.Subject)) != maxInviteSubject {
		t.Errorf("subject = %d runes", len([]rune(long.Subject)))
	}
}

// The template cannot add headers, and the link is escaped on the button.
func TestInviteEmailMessage(t *testing.T) {
	b, _ := notify.NewBrand("https://listening.example.com", "")
	link := "https://clerk.example.com/v1/tickets/accept?ticket=abc&x=1"
	e := InviteEmail(settings.InviteEmail{Subject: "Hi\r\nBcc: eve@example.com", Heading: "<b>H</b>", Message: "m", Button: "b"},
		"ann@example.com", b.Host, link)
	raw, err := notify.Message("from@example.com", []string{"ann@example.com"}, e, b, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	m, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil || m.Header.Get("Bcc") != "" || m.Header.Get("To") != "ann@example.com" || m.Header.Get("Subject") != "Hi Bcc: eve@example.com" {
		t.Errorf("headers = %v %v", m.Header, err)
	}
	text, html, err := e.Render(b)
	if err != nil || !strings.Contains(text, link) || !strings.Contains(html, "ticket=abc&amp;x=1") || strings.Contains(html, "<b>H</b>") {
		t.Errorf("render %v", err)
	}
	if strings.Contains(text+html, "alert recipient") || !strings.Contains(text, e.Reason) || !strings.Contains(html, "was invited to listen along") {
		t.Error("wrong footer")
	}
}
