package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/baoopn/spotify-tracker/internal/listen"
	"github.com/baoopn/spotify-tracker/internal/logging"
)

// LinkClaimer handles invite link claims (implemented by *listen.Links).
type LinkClaimer interface {
	Claim(ctx context.Context, in listen.ClaimInput) error
}

// POST /api/v1/listen/links/claim — public: {token, email,
// turnstile_token?}. It answers {"ok":true} and nothing else: a claim proves
// nothing about the email, so it signs nobody in. The token is in the body
// (never the URL) and is never logged.
func (h *Handler) listenClaim(w http.ResponseWriter, r *http.Request) {
	o := h.opts.Listen
	if o.Links == nil {
		writeError(w, http.StatusServiceUnavailable, "listen_unavailable", "invite links are not available")
		return
	}
	var in struct {
		Token          string `json:"token"`
		Email          string `json:"email"`
		TurnstileToken string `json:"turnstile_token"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	email, ok := listen.NormalizeEmail(listen.CleanText(in.Email, false))
	fields := map[string]string{}
	if !ok {
		fields["email"] = "must be a valid email address"
	}
	turnstile := strings.TrimSpace(in.TurnstileToken)
	if o.TurnstileSiteKey != "" && turnstile == "" {
		fields["turnstile"] = "Complete the check"
	}
	if len(fields) > 0 {
		writeValidation(w, fields)
		return
	}
	err := o.Links.Claim(r.Context(), listen.ClaimInput{Token: in.Token, Email: email, ClientHash: o.clientHash(r),
		TurnstileToken: turnstile, RemoteIP: remoteIP(r)})
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, okBody{OK: true})
	case errors.Is(err, listen.ErrLinkInvalid):
		writeError(w, http.StatusGone, "link_invalid", "this invite link is not valid any more")
	case errors.Is(err, listen.ErrEmailNotUsable):
		writeError(w, http.StatusConflict, "email_not_usable", "this email cannot be used with this link")
	case errors.Is(err, context.Canceled) || errors.Is(r.Context().Err(), context.Canceled):
		h.listenFormError(w, r, err) // the visitor left
	case errors.Is(err, listen.ErrAccountsUnavailable),
		errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, listen.ErrTurnstileUnavailable):
		h.log.WarnContext(r.Context(), "invite link claim: clerk unavailable", logging.Err(err))
		writeError(w, http.StatusServiceUnavailable, "clerk_unavailable", "sign-in is not available right now; try again soon")
	default:
		h.listenFormError(w, r, err)
	}
}
