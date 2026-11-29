package listen

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/baoopn/spotify-tracker/internal/logging"
	"github.com/baoopn/spotify-tracker/internal/platform/redisx"
	"github.com/baoopn/spotify-tracker/internal/store"
)

// Limits of invite links.
const (
	LinkTTL       = 7 * 24 * time.Hour
	LinkMaxOpen   = 50
	LinkLabelMax  = 80 // runes
	LinkMaxClaims = 5  // emails per link
	ClaimsPerHour = 10 // per client IP
	linkTokenLen  = 32 // bytes
	claimCleanup  = 15 * time.Second
)

var (
	// ErrLinkInvalid means the link cannot be claimed (unknown, expired,
	// cancelled, used or out of claims: never told apart).
	ErrLinkInvalid = store.ErrLinkInvalid
	// ErrEmailNotUsable means the email cannot be used with the link (revoked,
	// taken, an admin, banned or refused by Clerk: never told apart).
	ErrEmailNotUsable = store.ErrLinkEmail
	// ErrAccountExists means Clerk has an account with the address already.
	ErrAccountExists = errors.New("account exists")
	// ErrAccountsUnavailable means Clerk could not answer.
	ErrAccountsUnavailable = errors.New("clerk unavailable")
)

// NewLinkToken makes an invite link token and the hash that is stored. The
// token itself is shown once and never stored or logged.
func NewLinkToken() (token string, hash []byte, err error) {
	raw := make([]byte, linkTokenLen)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, fmt.Errorf("invite link token: %w", err)
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	return token, hashToken(token), nil
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// LinkAccounts is what Clerk knows about a claimed email.
type LinkAccounts struct {
	// Owned is set when an account has the email verified: someone can sign in
	// with it.
	Owned bool
	// UserIDs are the accounts with the email, verified or not, and Emails all
	// their addresses. They can only lead to a refusal.
	UserIDs, Emails []string
	// Refuse is set for an admin or banned account.
	Refuse bool
}

// linkDirectory is the part of Clerk a claim may use (implemented by
// *admin.LinkDirectory). It never changes an existing account, and nothing it
// returns lets anyone sign in: the visitor signs in with Clerk's emailed code.
type linkDirectory interface {
	// Lookup finds the accounts with an email. It reads only.
	Lookup(ctx context.Context, email string) (LinkAccounts, error)
	// Create adds an account with the email, no role and no password:
	// ErrAccountExists, ErrEmailNotUsable or ErrAccountsUnavailable. An
	// existing account stays as it is. On success it returns the account that
	// this call made.
	Create(ctx context.Context, email string) (store.LinkAccount, error)
	// RevokeInvitation revokes a pending Clerk invitation.
	RevokeInvitation(ctx context.Context, id string) error
}

// linkStore stores claims and audits (implemented by *store.Store).
type linkStore interface {
	LinkClaimable(ctx context.Context, hash []byte, email string, maxClaims int) error
	CheckListenerClaim(ctx context.Context, c store.LinkClaim, maxClaims int) error
	RecordLinkAccount(ctx context.Context, tokenHash []byte, a store.LinkAccount) error
	ClaimListenerLink(ctx context.Context, c store.LinkClaim, maxClaims int) (store.ClaimedLink, error)
	Audit(ctx context.Context, actor, action string, detail any, ip string) error
}

// Links handles invite link claims.
type Links struct {
	db    linkStore
	clerk linkDirectory
	gate  gate
	log   *slog.Logger
}

// NewLinks builds the claim handler.
func NewLinks(db linkStore, rdb *redis.Client, clerk linkDirectory, log *slog.Logger) *Links {
	return &Links{db: db, clerk: clerk, gate: newGate(rdb), log: log}
}

// WithTurnstile turns the Turnstile check on (v must not be a typed nil).
func (l *Links) WithTurnstile(v turnstileVerifier) *Links {
	l.gate.turnstile = v
	return l
}

// ClaimInput is a claim: an email (normalized) given by someone who holds a
// link. ClientHash, TurnstileToken and RemoteIP are as in RequestInput.
type ClaimInput struct {
	Token, Email   string
	ClientHash     string
	TurnstileToken string
	RemoteIP       string
}

// Claim makes sure a Clerk account with the email exists and notes the email
// on the link's pending listener row, so the visitor can sign in with the code
// Clerk emails. It proves nothing about the email: it returns no ticket,
// token or session, accepts nothing and changes no existing account. Errors:
// ErrRateLimited, the Turnstile errors, ErrLinkInvalid, ErrEmailNotUsable,
// ErrAccountsUnavailable. They never contain the token.
func (l *Links) Claim(ctx context.Context, in ClaimInput) error {
	err := l.gate.pass(ctx, redisx.KeyListenClaimRatePrefix, ClaimsPerHour,
		visitor{hash: in.ClientHash, token: in.TurnstileToken, ip: in.RemoteIP})
	if err != nil {
		return err
	}
	if raw, err := base64.RawURLEncoding.DecodeString(in.Token); err != nil || len(raw) != linkTokenLen {
		return ErrLinkInvalid
	}
	// The link first: nobody learns anything about an email without one.
	hash := hashToken(in.Token)
	if err := l.db.LinkClaimable(ctx, hash, in.Email, LinkMaxClaims); err != nil {
		return err
	}
	err = l.claim(ctx, hash, in.Email)
	if errors.Is(err, store.ErrAccountGone) {
		// The account was deleted as unused since it was looked up. Look again:
		// this try makes a new one.
		err = l.claim(ctx, hash, in.Email)
	}
	if errors.Is(err, store.ErrAccountGone) {
		return fmt.Errorf("%w: %w", ErrAccountsUnavailable, err)
	}
	return err
}

// claim makes the account, stores the claim and finishes it.
func (l *Links) claim(ctx context.Context, hash []byte, email string) error {
	acc, err := l.clerk.Lookup(ctx, email)
	if err != nil {
		return err
	}
	claim := store.LinkClaim{TokenHash: hash, Email: email}
	claim.UserIDs, claim.Emails, claim.Refuse = acc.UserIDs, acc.Emails, acc.Refuse
	// Nothing is created for an email the link may not have.
	if err := l.db.CheckListenerClaim(ctx, claim, LinkMaxClaims); err != nil {
		return err
	}
	// From here on finish even if the visitor leaves: an account is not left
	// without its claim.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), claimCleanup)
	defer cancel()
	if !acc.Owned {
		// The account first: a claim is stored only when someone can sign in
		// with the email, so a failure here uses no claim up.
		if claim, err = l.createAccount(ctx, claim); err != nil {
			return err
		}
	}
	c, err := l.db.ClaimListenerLink(ctx, claim, LinkMaxClaims)
	if err != nil {
		return err
	}
	if !c.Again {
		if err := l.db.Audit(ctx, email, "listener.link_claimed", map[string]any{"id": c.LinkID, "listener_id": c.ListenerID}, ""); err != nil {
			l.log.WarnContext(ctx, "audit write failed", logging.Err(err))
		}
	}
	if c.OldInvitationID != nil {
		if err := l.clerk.RevokeInvitation(ctx, *c.OldInvitationID); err != nil {
			l.log.WarnContext(ctx, "revoking the claimed listener's invitation failed",
				slog.Int64("listener_id", c.ListenerID), logging.Err(err))
		}
	}
	return nil
}

// createAccount makes a Clerk account for the claim's email. Refuse is set on
// the returned claim when nobody could sign in with the email (the attempt
// then counts as a refused one).
func (l *Links) createAccount(ctx context.Context, claim store.LinkClaim) (store.LinkClaim, error) {
	made, err := l.clerk.Create(ctx, claim.Email)
	switch {
	case err == nil:
		// Recorded only here, where our own call made it: only recorded
		// accounts are ever deleted as unused.
		made.Email = claim.Email
		if err := l.db.RecordLinkAccount(ctx, claim.TokenHash, made); err != nil {
			l.log.ErrorContext(ctx, "recording the account of an invite link claim failed; it will never be deleted",
				slog.String("clerk_user_id", made.ClerkUserID), logging.Err(err))
		}
		return claim, nil
	case errors.Is(err, ErrEmailNotUsable):
		claim.Refuse = true
		return claim, nil
	case !errors.Is(err, ErrAccountExists):
		return claim, err
	}
	// Someone has it now (a claim at the same time), or Clerk keeps an
	// unverified address for another account: only an owner counts.
	acc, err := l.clerk.Lookup(ctx, claim.Email)
	if err != nil {
		return claim, err
	}
	claim.UserIDs, claim.Emails, claim.Refuse = acc.UserIDs, acc.Emails, acc.Refuse || !acc.Owned
	return claim, nil
}
