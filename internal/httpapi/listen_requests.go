package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/baoopn/spotify-tracker/internal/analytics"
	"github.com/baoopn/spotify-tracker/internal/listen"
	"github.com/baoopn/spotify-tracker/internal/logging"
)

// RequestSubmitter stores "Request an invite" submissions (implemented by
// *listen.Requests).
type RequestSubmitter interface {
	Submit(ctx context.Context, in listen.RequestInput) error
}

type okBody struct {
	OK bool `json:"ok"`
}

func accepted(w http.ResponseWriter) { writeJSON(w, http.StatusAccepted, okBody{OK: true}) }

// remoteIP is the client IP from the trusted-proxy rules (for Turnstile
// only; it is never stored), or "" when they give none: the TCP peer may
// then be a proxy, and Cloudflare must not be told that a proxy solved it.
func remoteIP(r *http.Request) string { return middleware.GetClientIP(r.Context()) }

// clientHash is the salted, one-way hash of the client IP.
func (o *ListenOptions) clientHash(r *http.Request) string {
	ip, _ := clientIPKey(r)
	if o.ClientHash != nil {
		return o.ClientHash(ip)
	}
	return analytics.HashIP("", "listen-request", ip)
}

// statusClientClosed marks a request whose client went away (never seen by
// the client; the access log shows it).
const statusClientClosed = 499

// listenFormError writes the response of a failed public form: the
// Turnstile check, the rate limit, or an internal error.
func (h *Handler) listenFormError(w http.ResponseWriter, r *http.Request, err error) {
	var limited listen.ErrRateLimited
	switch {
	case errors.Is(err, listen.ErrTurnstileFailed):
		// The error names only known codes, never the token.
		h.log.InfoContext(r.Context(), "turnstile check refused", logging.Err(err))
		writeValidation(w, map[string]string{"turnstile": "The check failed. Try again."})
	case errors.Is(err, listen.ErrTurnstileUnavailable):
		h.log.WarnContext(r.Context(), "turnstile check unavailable", logging.Err(err))
		writeError(w, http.StatusServiceUnavailable, "turnstile_unavailable", "the check could not be verified; try again soon")
	case errors.As(err, &limited):
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(limited.RetryAfter.Seconds()+0.999))))
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many requests; try again later")
	case errors.Is(r.Context().Err(), context.Canceled):
		// The visitor left: nobody reads the answer, and nothing is wrong.
		w.WriteHeader(statusClientClosed)
	default:
		h.internalError(w, r, err)
	}
}

// POST /api/v1/listen/requests — public "Request an invite": {name, email,
// message?, website?, turnstile_token?}. Valid input always answers 202 {"ok":true}, whatever
// is known about the email, so it reveals nothing. website is a honeypot.
func (h *Handler) listenRequest(w http.ResponseWriter, r *http.Request) {
	o := h.opts.Listen
	if o.Requests == nil {
		writeError(w, http.StatusServiceUnavailable, "listen_unavailable", "invite requests are not available")
		return
	}
	var in struct {
		Name    string `json:"name"`
		Email   string `json:"email"`
		Message string `json:"message"`
		Website string `json:"website"`
		// TurnstileToken is the Cloudflare Turnstile response (when on).
		TurnstileToken string `json:"turnstile_token"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if listen.CleanText(in.Website, false) != "" {
		accepted(w) // a bot filled the hidden field: store nothing
		return
	}
	name, message := listen.CleanText(in.Name, false), listen.CleanText(in.Message, true)
	email, ok := listen.NormalizeEmail(listen.CleanText(in.Email, false))
	fields := map[string]string{}
	if n := utf8.RuneCountInString(name); n < 1 || n > listen.RequestNameMax {
		fields["name"] = "must be 1 to " + strconv.Itoa(listen.RequestNameMax) + " characters"
	}
	if !ok {
		fields["email"] = "must be a valid email address"
	}
	if utf8.RuneCountInString(message) > listen.RequestMessageMax {
		fields["message"] = "must be at most " + strconv.Itoa(listen.RequestMessageMax) + " characters"
	}
	token := strings.TrimSpace(in.TurnstileToken)
	if o.TurnstileSiteKey != "" && token == "" {
		fields["turnstile"] = "Complete the check"
	}
	if len(fields) > 0 {
		writeValidation(w, fields)
		return
	}
	err := o.Requests.Submit(r.Context(), listen.RequestInput{Name: name, Email: email, Message: message,
		Country: analytics.Country(r), ClientHash: o.clientHash(r), TurnstileToken: token, RemoteIP: remoteIP(r)})
	if err != nil {
		h.listenFormError(w, r, err)
		return
	}
	accepted(w)
}
