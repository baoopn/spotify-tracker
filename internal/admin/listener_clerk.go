package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/clerk/clerk-sdk-go/v2"
	"github.com/clerk/clerk-sdk-go/v2/invitation"
	"github.com/clerk/clerk-sdk-go/v2/user"
)

// listenerClerk is the part of Clerk's Backend API the listener admin
// routes use (tests replace it).
type listenerClerk interface {
	// Invite creates a Clerk invitation with the listener role in
	// public_metadata; its link lands on redirectURL. With notify Clerk emails
	// it; link is the invitation URL, which signs the holder up with a verified
	// email: it goes to that email only and is never logged.
	Invite(ctx context.Context, email, redirectURL string, notify bool) (invitationID, link string, err error)
	// RevokeInvitation revokes a pending invitation. An invitation that is
	// already accepted or revoked is not an error.
	RevokeInvitation(ctx context.Context, id string) error
	// FindUser finds the Clerk user who owns this email address: it is verified
	// on the account. An unverified address proves nothing and is not found.
	FindUser(ctx context.Context, email string) (id, role string, found bool, err error)
	// UserRole reads a user's public_metadata.role (found is false when
	// Clerk no longer has the user).
	UserRole(ctx context.Context, userID string) (role string, found bool, err error)
	// SetRole sets public_metadata.role; nil deletes it.
	SetRole(ctx context.Context, userID string, role *string) error
}

// sdkListenerClerk calls Clerk through the SDK (the key is set by
// NewAuthenticator).
type sdkListenerClerk struct{}

func (sdkListenerClerk) Invite(ctx context.Context, email, redirectURL string, notify bool) (string, string, error) {
	meta := json.RawMessage(`{"role":"` + ListenerRole + `"}`)
	ignore := true
	params := &invitation.CreateParams{EmailAddress: email, PublicMetadata: &meta, Notify: &notify,
		IgnoreExisting: &ignore}
	if redirectURL != "" {
		params.RedirectURL = &redirectURL
	}
	inv, err := invitation.Create(ctx, params)
	if err != nil {
		return "", "", err
	}
	return inv.ID, inv.URL, nil
}

func (sdkListenerClerk) RevokeInvitation(ctx context.Context, id string) error {
	_, err := invitation.Revoke(ctx, id)
	switch clerkStatus(err) {
	case http.StatusNotFound, http.StatusBadRequest, http.StatusUnprocessableEntity:
		return nil // already accepted, revoked or gone
	}
	return err
}

func (sdkListenerClerk) FindUser(ctx context.Context, email string) (string, string, bool, error) {
	list, err := user.List(ctx, usersWithEmail(email))
	if err != nil {
		return "", "", false, stripURL(err)
	}
	for _, u := range list.Users {
		if ownsEmail(u, email) {
			return u.ID, metadataRole(u.PublicMetadata), true, nil
		}
	}
	return "", "", false, nil
}

// usersWithEmail lists the users with an email address, verified or not.
// Several may have it (only a verified address is unique), so it asks for
// more than Clerk's default page.
func usersWithEmail(email string) *user.ListParams {
	limit := int64(100)
	return &user.ListParams{ListParams: clerk.ListParams{Limit: &limit}, EmailAddresses: []string{email}}
}

// ownsEmail reports whether email is a verified address of u.
func ownsEmail(u *clerk.User, email string) bool {
	if u == nil {
		return false
	}
	for _, e := range u.EmailAddresses {
		if e != nil && strings.EqualFold(e.EmailAddress, email) && e.Verification != nil && e.Verification.Status == "verified" {
			return true
		}
	}
	return false
}

// stripURL drops the request URL (it has the email in its query) from a
// network error, so it can be logged.
func stripURL(err error) error {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		return uerr.Err
	}
	return err
}

func (sdkListenerClerk) UserRole(ctx context.Context, userID string) (string, bool, error) {
	u, err := user.Get(ctx, userID)
	if clerkStatus(err) == http.StatusNotFound {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return metadataRole(u.PublicMetadata), true, nil
}

func (sdkListenerClerk) SetRole(ctx context.Context, userID string, role *string) error {
	raw, err := json.Marshal(map[string]*string{"role": role})
	if err != nil {
		return err
	}
	meta := json.RawMessage(raw)
	_, err = user.UpdateMetadata(ctx, userID, &user.UpdateMetadataParams{PublicMetadata: &meta})
	return err
}

// clerkRejected reports whether Clerk refused the request (a 4xx other
// than 429), and its first message.
func clerkRejected(err error) (string, bool) {
	var apiErr *clerk.APIErrorResponse
	if !errors.As(err, &apiErr) || apiErr.HTTPStatusCode < 400 || apiErr.HTTPStatusCode >= 500 ||
		apiErr.HTTPStatusCode == http.StatusTooManyRequests {
		return "", false
	}
	for _, e := range apiErr.Errors {
		if e.LongMessage != "" {
			return e.LongMessage, true
		}
		if e.Message != "" {
			return e.Message, true
		}
	}
	return "Clerk refused the request", true
}
