package listen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// TurnstileVerifyURL is Cloudflare's Turnstile siteverify endpoint.
const TurnstileVerifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"

const (
	turnstileTimeout = 5 * time.Second
	// turnstileTokenMax is Cloudflare's documented longest token.
	turnstileTokenMax = 2048
	// TurnstileActionRequest and TurnstileActionClaim are the widget actions
	// of the public /listen forms. A reply without an action is accepted (the
	// widget may not set one).
	TurnstileActionRequest = "listen-request"
	// TurnstileActionClaim is the action of invite link claims.
	TurnstileActionClaim = "listen-claim"
)

var (
	// ErrTurnstileFailed means Cloudflare rejected the token (or it was made
	// for another site).
	ErrTurnstileFailed = errors.New("turnstile check failed")
	// ErrTurnstileUnavailable means siteverify could not answer.
	ErrTurnstileUnavailable = errors.New("turnstile siteverify unavailable")
)

// turnstileCodes are Cloudflare's documented error codes: only these are put
// in errors (and logs). The value reports that the code is our setup or
// Cloudflare's failure, not the visitor's.
var turnstileCodes = map[string]bool{
	"missing-input-secret":   true,
	"invalid-input-secret":   true,
	"internal-error":         true,
	"bad-request":            true,
	"missing-input-response": false,
	"invalid-input-response": false,
	"timeout-or-duplicate":   false,
}

// Turnstile verifies Cloudflare Turnstile tokens server-side. The secret
// and the tokens are never logged or put in errors.
type Turnstile struct {
	secret string
	// hostname, when set, must match the hostname in Cloudflare's reply (the
	// site the widget ran on).
	hostname string
	// action is the widget action a reply may name.
	action string
	url    string
	client *http.Client
}

// NewTurnstile builds a verifier for secret and one form's widget action.
// hostname is the expected site host ("" skips the host and action checks,
// e.g. in development).
func NewTurnstile(secret, hostname, action string) *Turnstile {
	return &Turnstile{secret: secret, hostname: strings.ToLower(hostname), action: action, url: TurnstileVerifyURL,
		client: &http.Client{Timeout: turnstileTimeout}}
}

type siteverifyReply struct {
	Success    bool     `json:"success"`
	Hostname   string   `json:"hostname"`
	Action     string   `json:"action"`
	ErrorCodes []string `json:"error-codes"`
}

// Verify checks token for the client at remoteIP ("" sends none). It returns
// an error wrapping ErrTurnstileFailed when Cloudflare says no (or the
// hostname or action differs), one wrapping ErrTurnstileUnavailable when
// Cloudflare cannot answer (network error, timeout, non-200 reply, our secret
// refused), and the context's error when the visitor went away. Errors carry
// only known codes and fixed reasons, so they are safe to log.
func (t *Turnstile) Verify(parent context.Context, token, remoteIP string) error {
	if len(token) > turnstileTokenMax {
		return fmt.Errorf("%w: token too long", ErrTurnstileFailed)
	}
	form := url.Values{"secret": {t.secret}, "response": {token}}
	if remoteIP != "" {
		form.Set("remoteip", remoteIP)
	}
	ctx, cancel := context.WithTimeout(parent, turnstileTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("%w: bad request", ErrTurnstileUnavailable)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := t.client.Do(req)
	if err != nil {
		if errors.Is(parent.Err(), context.Canceled) {
			return parent.Err() // the visitor left; Cloudflare is fine
		}
		// stripURL keeps the message short; the URL holds no secret.
		return fmt.Errorf("%w: %w", ErrTurnstileUnavailable, stripURL(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: siteverify answered %d", ErrTurnstileUnavailable, resp.StatusCode)
	}
	var reply siteverifyReply
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&reply); err != nil {
		if errors.Is(parent.Err(), context.Canceled) {
			return parent.Err()
		}
		return fmt.Errorf("%w: bad reply", ErrTurnstileUnavailable)
	}
	if !reply.Success {
		return replyError(reply.ErrorCodes)
	}
	if t.hostname == "" {
		return nil // development: test keys reply with another host and action
	}
	if !strings.EqualFold(reply.Hostname, t.hostname) {
		return fmt.Errorf("%w: hostname mismatch", ErrTurnstileFailed)
	}
	if reply.Action != "" && reply.Action != t.action {
		return fmt.Errorf("%w: action mismatch", ErrTurnstileFailed)
	}
	return nil
}

// replyError turns Cloudflare's error codes into an error that names only
// documented codes.
func replyError(codes []string) error {
	base := ErrTurnstileFailed
	var known []string
	for _, c := range codes {
		ours, ok := turnstileCodes[c]
		if !ok {
			continue
		}
		known = append(known, c)
		if ours {
			base = ErrTurnstileUnavailable
		}
	}
	if len(known) == 0 {
		return fmt.Errorf("%w: no known error code", base)
	}
	return fmt.Errorf("%w: %s", base, strings.Join(known, ", "))
}
