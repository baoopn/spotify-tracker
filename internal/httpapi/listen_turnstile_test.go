package httpapi

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/baoopn/spotify-tracker/internal/listen"
)

// Cloudflare's documented always-pass test site key.
const testSiteKey = "1x00000000000000000000AA"

func TestListenConfigTurnstileKey(t *testing.T) {
	for _, c := range []struct {
		o    *ListenOptions
		want string
	}{
		{&ListenOptions{Enabled: true, TurnstileSiteKey: testSiteKey}, `"turnstile_site_key":"` + testSiteKey + `"`},
		{&ListenOptions{Enabled: true}, `"turnstile_site_key":null`},
		{&ListenOptions{Enabled: false, TurnstileSiteKey: testSiteKey}, `"turnstile_site_key":null`},
	} {
		if rec, out := get(t, listenRouter(c.o, nil), "/api/v1/listen/config"); rec.Code != 200 || !strings.Contains(string(out["data"]), c.want) {
			t.Errorf("config = %s, want %s", out["data"], c.want)
		}
	}
}

func TestListenRequestTurnstile(t *testing.T) {
	const body = `{"name":"Ann","email":"ann@example.com","turnstile_token":" tok-1 "}`
	sub := &fakeSubmitter{}
	on := listenRouter(&ListenOptions{Enabled: true, Requests: sub, TurnstileSiteKey: testSiteKey}, nil)

	if rec := post(on, "/api/v1/listen/requests", body); rec.Code != 202 || len(sub.got) != 1 ||
		sub.got[0].TurnstileToken != "tok-1" {
		t.Fatalf("pass = %d %s %+v", rec.Code, rec.Body, sub.got)
	}
	// No client IP from the proxy rules (the configured header is missing):
	// the TCP peer is not sent.
	if ip := sub.got[0].RemoteIP; ip != "" {
		t.Errorf("remote ip = %q", ip)
	}
	// Missing or empty token: 422 before anything is submitted.
	for _, b := range []string{`{"name":"Ann","email":"ann@example.com"}`, `{"name":"Ann","email":"ann@example.com","turnstile_token":"  "}`} {
		rec := post(on, "/api/v1/listen/requests", b)
		if rec.Code != 422 || !strings.Contains(rec.Body.String(), `"turnstile":"Complete the check"`) {
			t.Errorf("missing = %d %s", rec.Code, rec.Body)
		}
	}
	if len(sub.got) != 1 {
		t.Errorf("missing token submitted: %d", len(sub.got))
	}
	sub.err = listen.ErrTurnstileFailed
	if rec := post(on, "/api/v1/listen/requests", body); rec.Code != 422 ||
		!strings.Contains(rec.Body.String(), `"turnstile":"The check failed. Try again."`) {
		t.Errorf("failed = %d %s", rec.Code, rec.Body)
	}
	sub.err = listen.ErrTurnstileUnavailable
	rec := post(on, "/api/v1/listen/requests", body)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"turnstile_unavailable"`) ||
		strings.Contains(rec.Body.String(), "tok-1") {
		t.Errorf("unavailable = %d %s", rec.Code, rec.Body)
	}
	// The honeypot still answers 202 without a check.
	sub.err, sub.got = nil, nil
	if rec := post(on, "/api/v1/listen/requests", `{"name":"Bot","email":"b@example.com","website":"x"}`); rec.Code != 202 || len(sub.got) != 0 {
		t.Errorf("honeypot = %d, submitted %d", rec.Code, len(sub.got))
	}

	// Turnstile off: no token needed.
	off := listenRouter(&ListenOptions{Enabled: true, Requests: sub}, nil)
	if rec := post(off, "/api/v1/listen/requests", `{"name":"Ann","email":"ann@example.com"}`); rec.Code != 202 || len(sub.got) != 1 {
		t.Errorf("off = %d %s", rec.Code, rec.Body)
	}
}

func TestRemoteIPFollowsClientIPRules(t *testing.T) {
	var got string
	h := middleware.ClientIPFromHeader("CF-Connecting-IP")(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = remoteIP(r) }))
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.RemoteAddr = "10.0.0.1:4000"
	h.ServeHTTP(httptest.NewRecorder(), req)
	if got != "" {
		t.Errorf("missing header: %q", got)
	}
	req.Header.Set("CF-Connecting-IP", "192.168.7.7")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if got != "192.168.7.7" {
		t.Errorf("header: %q", got)
	}
}

// A visitor who leaves during the check is not an error.
func TestListenRequestClientGone(t *testing.T) {
	sub := &fakeSubmitter{err: context.Canceled}
	var logs bytes.Buffer
	h := &Handler{log: slog.New(slog.NewTextHandler(&logs, nil)), opts: Options{Listen: &ListenOptions{Enabled: true, Requests: sub}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rec := httptest.NewRecorder()
	h.listenRequest(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"A","email":"a@example.com"}`)).WithContext(ctx))
	if rec.Code != 499 || logs.Len() != 0 {
		t.Errorf("gone = %d, logs %s", rec.Code, logs.String())
	}
}
