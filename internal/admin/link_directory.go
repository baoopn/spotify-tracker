package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/clerk/clerk-sdk-go/v2"
	"github.com/clerk/clerk-sdk-go/v2/user"

	"github.com/baoopn/spotify-tracker/internal/listen"
	"github.com/baoopn/spotify-tracker/internal/logging"
	"github.com/baoopn/spotify-tracker/internal/store"
)

// LinkDirectory is what an invite link claim may do in Clerk: find the
// accounts with an email, create one (no role, no password), and revoke an
// invitation. It cannot sign anyone in and never changes an account. It also
// deletes accounts it created that nobody ever used (see InspectUnused).
//
// Clerk marks the email of an account made through its Backend API as
// verified. That lets nobody in: the account has no password and no session
// is made, so the only way in is the code Clerk emails to that address. It is
// why admin emails are refused before anything is created.
type LinkDirectory struct {
	auth *Authenticator
	// Test seams; nil calls Clerk.
	list   func(ctx context.Context, p *user.ListParams) (*clerk.UserList, error)
	create func(ctx context.Context, p *user.CreateParams) (*clerk.User, error)
	revoke func(ctx context.Context, id string) error
	unused unusedReads
}

// NewLinkDirectory builds a LinkDirectory; auth knows the admins.
func NewLinkDirectory(auth *Authenticator) *LinkDirectory {
	return &LinkDirectory{auth: auth, list: user.List, create: user.Create, revoke: sdkListenerClerk{}.RevokeInvitation,
		unused: clerkUnusedReads()}
}

// Lookup finds the Clerk accounts with email (reading only). Owned is set when
// it is a verified address of one of them. Refuse is set for an admin (by
// email, user ID or role) or a banned account; there, as in UserIDs and
// Emails, an unverified address counts too.
func (d *LinkDirectory) Lookup(ctx context.Context, email string) (listen.LinkAccounts, error) {
	out := listen.LinkAccounts{Refuse: d.auth.isAdmin(User{Email: email})}
	if out.Refuse {
		return out, nil // no need to ask
	}
	res, err := d.list(ctx, usersWithEmail(email))
	if err != nil {
		return out, fmt.Errorf("%w: %w", listen.ErrAccountsUnavailable, stripURL(err))
	}
	for _, u := range res.Users {
		if u == nil {
			continue
		}
		out.Owned = out.Owned || ownsEmail(u, email)
		out.UserIDs = append(out.UserIDs, u.ID)
		role := metadataRole(u.PublicMetadata)
		out.Refuse = out.Refuse || u.Banned || d.auth.isAdmin(User{ID: u.ID, Role: role})
		for _, e := range u.EmailAddresses {
			if e == nil {
				continue
			}
			addr := strings.ToLower(e.EmailAddress)
			out.Emails = append(out.Emails, addr)
			out.Refuse = out.Refuse || d.auth.isAdmin(User{Email: addr})
		}
	}
	return out, nil
}

// Create adds an account with email: no role, no password, no session. It
// answers listen.ErrAccountExists when Clerk has the address already,
// listen.ErrEmailNotUsable when Clerk refuses the address itself, and
// listen.ErrAccountsUnavailable for everything else (also a setup problem of
// the Clerk instance, which is logged as an error).
func (d *LinkDirectory) Create(ctx context.Context, email string) (store.LinkAccount, error) {
	skip := true
	u, err := d.create(ctx, &user.CreateParams{EmailAddresses: &[]string{email}, SkipPasswordRequirement: &skip})
	if err == nil {
		return store.LinkAccount{ClerkUserID: u.ID, Email: email, AccountCreatedAt: time.UnixMilli(u.CreatedAt)}, nil
	}
	var apiErr *clerk.APIErrorResponse
	if errors.As(err, &apiErr) {
		for _, e := range apiErr.Errors {
			switch {
			case e.Code == "form_identifier_exists":
				return store.LinkAccount{}, listen.ErrAccountExists
			case addressRefused(e):
				d.auth.log.WarnContext(ctx, "clerk refused the address of an invite link claim", slog.String("code", e.Code))
				return store.LinkAccount{}, listen.ErrEmailNotUsable
			}
		}
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		d.auth.log.ErrorContext(ctx, "creating the account of an invite link claim failed", logging.Err(stripURL(err)))
	}
	return store.LinkAccount{}, fmt.Errorf("%w: %w", listen.ErrAccountsUnavailable, stripURL(err))
}

// addressRefused reports whether a Clerk error is about the address itself:
// blocked or disposable, not on the allow list or on the block list, or not a
// valid address.
func addressRefused(e clerk.Error) bool {
	switch e.Code {
	case "form_email_address_blocked", "not_allowed_access":
		return true
	case "form_param_format_invalid":
		var meta struct {
			ParamName string `json:"param_name"`
		}
		_ = json.Unmarshal(e.Meta, &meta)
		return strings.HasPrefix(meta.ParamName, "email_address")
	}
	return false
}

// RevokeInvitation revokes a pending invitation.
func (d *LinkDirectory) RevokeInvitation(ctx context.Context, id string) error {
	return d.revoke(ctx, id)
}

// isAdmin reports whether u is an admin, also by a role named "admin" that
// this app's settings do not use (the Clerk instance may serve other apps).
func (a *Authenticator) isAdmin(u User) bool {
	return a.allowed(u) || strings.EqualFold(u.Role, "admin")
}
