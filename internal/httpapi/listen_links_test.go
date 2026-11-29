package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/baoopn/spotify-tracker/internal/listen"
)

type fakeClaimer struct {
	got []listen.ClaimInput
	err error
}

func (f *fakeClaimer) Claim(_ context.Context, in listen.ClaimInput) error {
	f.got = append(f.got, in)
	return f.err
}

const claimPath = "/api/v1/listen/links/claim"

func TestListenClaimEndpoint(t *testing.T) {
	cl := &fakeClaimer{}
	h := listenRouter(&ListenOptions{Enabled: true, Links: cl, ClientHash: func(string) string { return "hashed" }}, nil)
	const body = `{"token":"tok-secret","email":" Ann@Example.com "}`
	rec := post(h, claimPath, body)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"ok":true}` || rec.Header().Get("Cache-Control") != "no-store" ||
		len(rec.Result().Cookies()) != 0 {
		t.Fatalf("claim = %d %s %v", rec.Code, rec.Body, rec.Header())
	}
	if in := cl.got[0]; in.Token != "tok-secret" || in.Email != "ann@example.com" || in.ClientHash != "hashed" || in.RemoteIP != "" {
		t.Errorf("input = %+v", in)
	}

	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{listen.ErrLinkInvalid, 410, "link_invalid"},
		{listen.ErrEmailNotUsable, 409, "email_not_usable"},
		{fmt.Errorf("%w: 500", listen.ErrAccountsUnavailable), 503, "clerk_unavailable"},
		{fmt.Errorf("%w: %w", listen.ErrAccountsUnavailable, context.DeadlineExceeded), 503, "clerk_unavailable"},
		{fmt.Errorf("claim: %w", context.DeadlineExceeded), 503, "clerk_unavailable"},
		{fmt.Errorf("%w: %w", listen.ErrTurnstileUnavailable, context.DeadlineExceeded), 503, "turnstile_unavailable"},
		{listen.ErrTurnstileUnavailable, 503, "turnstile_unavailable"},
		{listen.ErrTurnstileFailed, 422, "validation_failed"},
		{listen.ErrRateLimited{RetryAfter: time.Minute}, 429, "rate_limited"},
		{errors.New("db"), 500, "internal"},
	} {
		cl.err = c.err
		rec := post(h, claimPath, body)
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), `"code":"`+c.code) || strings.Contains(rec.Body.String(), "tok-secret") {
			t.Errorf("%v = %d %s", c.err, rec.Code, rec.Body)
		}
		if c.status == 429 && rec.Header().Get("Retry-After") != "60" {
			t.Errorf("Retry-After = %q", rec.Header().Get("Retry-After"))
		}
	}

	cl.err, cl.got = nil, nil
	for body, want := range map[string]int{
		`{"token":"t","email":"nope"}`:                                            422,
		`{"token":"t","email":"a@example.com","role":"admin"}`:                    400,
		`{"token":"` + strings.Repeat("a", 17<<10) + `","email":"a@example.com"}`: 400,
		`nope`: 400,
	} {
		if rec := post(h, claimPath, body); rec.Code != want {
			t.Errorf("%.40s = %d", body, rec.Code)
		}
	}
	if len(cl.got) != 0 {
		t.Errorf("invalid input claimed: %+v", cl.got)
	}
	if rec := post(listenRouter(&ListenOptions{Links: cl}, nil), claimPath, body); rec.Code != 404 || !strings.Contains(rec.Body.String(), "listen_disabled") {
		t.Errorf("disabled = %d %s", rec.Code, rec.Body)
	}
	if rec := post(listenRouter(&ListenOptions{Enabled: true}, nil), claimPath, body); rec.Code != 503 || !strings.Contains(rec.Body.String(), "listen_unavailable") {
		t.Errorf("no clerk = %d %s", rec.Code, rec.Body)
	}
	// The token is not accepted in the URL.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, claimPath+"?token=tok-secret&email=a@example.com", nil))
	if rec.Code != 405 || len(cl.got) != 0 {
		t.Errorf("GET = %d", rec.Code)
	}
}

func TestListenClaimTurnstileAndLogs(t *testing.T) {
	cl := &fakeClaimer{}
	var logs bytes.Buffer
	h := &Handler{log: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		opts: Options{Listen: &ListenOptions{Enabled: true, Links: cl, TurnstileSiteKey: testSiteKey}}}
	r := chi.NewRouter()
	r.Use(accessLog(h.log))
	r.Route("/api/v1", h.mountListen)
	rec := post(r, claimPath, `{"token":"tok-secret","email":"a@example.com"}`)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), `"turnstile":"Complete the check"`) || len(cl.got) != 0 {
		t.Errorf("missing check = %d %s", rec.Code, rec.Body)
	}
	for _, err := range []error{nil, listen.ErrLinkInvalid, listen.ErrEmailNotUsable, listen.ErrAccountsUnavailable, errors.New("db")} {
		cl.err = err
		post(r, claimPath, `{"token":"tok-secret","email":"a@example.com","turnstile_token":"ts-secret"}`)
	}
	if len(cl.got) != 5 || cl.got[0].TurnstileToken != "ts-secret" {
		t.Errorf("claims = %+v", cl.got)
	}
	if logs.Len() == 0 || strings.Contains(logs.String(), "secret") {
		t.Errorf("no logs, or a token was logged: %s", logs.String())
	}
}

// The request's own deadline is an outage too, a visitor who left is not.
func TestListenClaimDeadlineAndCancel(t *testing.T) {
	for _, c := range []struct {
		ctx  func() (context.Context, context.CancelFunc)
		code int
	}{
		{func() (context.Context, context.CancelFunc) { return context.WithTimeout(context.Background(), 0) }, 503},
		{func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, cancel
		}, 499},
	} {
		ctx, cancel := c.ctx()
		cl := &fakeClaimer{err: fmt.Errorf("%w: %w", listen.ErrAccountsUnavailable, ctx.Err())}
		h := listenRouter(&ListenOptions{Enabled: true, Links: cl}, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, claimPath, strings.NewReader(`{"token":"t","email":"a@example.com"}`)).WithContext(ctx))
		if rec.Code != c.code {
			t.Errorf("%v = %d %s", ctx.Err(), rec.Code, rec.Body)
		}
		cancel()
	}
}

func TestV1HandlerHasNoClaim(t *testing.T) {
	h := &Handler{log: slog.New(slog.DiscardHandler), opts: Options{Listen: &ListenOptions{Enabled: true, Links: &fakeClaimer{}}}}
	for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut} {
		rec := httptest.NewRecorder()
		h.V1Handler().ServeHTTP(rec, httptest.NewRequest(m, claimPath, strings.NewReader(`{}`)))
		if rec.Code != 404 {
			t.Errorf("%s = %d", m, rec.Code)
		}
	}
}
