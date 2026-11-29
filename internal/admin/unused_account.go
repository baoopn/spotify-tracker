package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/clerk/clerk-sdk-go/v2"
	"github.com/clerk/clerk-sdk-go/v2/session"
	"github.com/clerk/clerk-sdk-go/v2/user"

	"github.com/baoopn/spotify-tracker/internal/store"
)

const (
	// Clerk's creation time must be the recorded one, and close to when we
	// recorded it.
	unusedCreatedExact = time.Second
	unusedCreatedClose = 5 * time.Minute
)

// unusedReads are the Clerk reads behind InspectUnused: response bodies, so a
// field that is missing can be told from an empty one (tests replace them).
type unusedReads struct {
	user     func(ctx context.Context, id string) (json.RawMessage, error)
	sessions func(ctx context.Context, id string) (json.RawMessage, error)
	orgs     func(ctx context.Context, id string) (json.RawMessage, error)
	remove   func(ctx context.Context, id string) error
}

func clerkUnusedReads() unusedReads {
	raw := func(r clerk.APIResource, err error) (json.RawMessage, error) {
		if err != nil {
			return nil, err
		}
		if r.Response == nil {
			return nil, errors.New("clerk: no response")
		}
		return r.Response.RawJSON, nil
	}
	return unusedReads{
		user: func(ctx context.Context, id string) (json.RawMessage, error) {
			u, err := user.Get(ctx, id)
			return raw(u.APIResource, err)
		},
		// No status filter: sessions of any status.
		sessions: func(ctx context.Context, id string) (json.RawMessage, error) {
			l, err := session.List(ctx, &session.ListParams{UserID: &id})
			return raw(l.APIResource, err)
		},
		orgs: func(ctx context.Context, id string) (json.RawMessage, error) {
			l, err := user.ListOrganizationMemberships(ctx, id, &user.ListOrganizationMembershipsParams{})
			return raw(l.APIResource, err)
		},
		remove: func(ctx context.Context, id string) error {
			_, err := user.Delete(ctx, id)
			return err
		},
	}
}

// InspectUnused re-reads an account that a link claim created and reports why
// it must stay, "" only when it is exactly as our create call left it: never
// signed in, no session, no metadata or role, no admin, only our email and no
// other way to identify it, not banned or locked, no organization. A field
// that cannot be read keeps it.
func (d *LinkDirectory) InspectUnused(ctx context.Context, a store.LinkAccount) (keep string, gone bool, err error) {
	raw, err := d.unused.user(ctx, a.ClerkUserID)
	if clerkStatus(err) == http.StatusNotFound {
		return "", true, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read account: %w", stripURL(err))
	}
	if keep = d.userInUse(raw, a); keep != "" {
		return keep, false, nil
	}
	raw, err = d.unused.sessions(ctx, a.ClerkUserID)
	if err != nil {
		return "", false, fmt.Errorf("read sessions: %w", stripURL(err))
	}
	if !emptyList(raw) {
		return "sessions", false, nil
	}
	raw, err = d.unused.orgs(ctx, a.ClerkUserID)
	switch clerkStatus(err) {
	case http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity:
		return "", false, nil // organizations are off for this Clerk instance
	}
	if err != nil {
		return "", false, fmt.Errorf("read organizations: %w", stripURL(err))
	}
	if !emptyList(raw) {
		return "organizations", false, nil
	}
	return "", false, nil
}

// DeleteUnused deletes an account; gone reports that Clerk had it no longer.
func (d *LinkDirectory) DeleteUnused(ctx context.Context, clerkUserID string) (gone bool, err error) {
	err = d.unused.remove(ctx, clerkUserID)
	if clerkStatus(err) == http.StatusNotFound {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("delete account: %w", stripURL(err))
	}
	return false, nil
}

// emptyList reports whether a Clerk list reply says, in both its fields, that
// there is nothing.
func emptyList(raw json.RawMessage) bool {
	var l struct {
		Data  *[]json.RawMessage `json:"data"`
		Total *int64             `json:"total_count"`
	}
	return json.Unmarshal(raw, &l) == nil && l.Data != nil && len(*l.Data) == 0 && l.Total != nil && *l.Total == 0
}

// userInUse is why a Clerk user is not an untouched account of a claim: the
// first field that is not as our create call left it, or cannot be read. ""
// for none.
func (d *LinkDirectory) userInUse(raw json.RawMessage, a store.LinkAccount) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return "unreadable"
	}
	var id string
	if json.Unmarshal(m["id"], &id) != nil || id != a.ClerkUserID {
		return "id"
	}
	// Each group lists the values an untouched account has.
	for _, g := range []struct {
		values []string
		fields []string
	}{
		{[]string{"null"}, []string{"last_sign_in_at", "username", "external_id"}},
		{[]string{"false"}, []string{"banned", "locked", "password_enabled", "two_factor_enabled", "totp_enabled", "backup_code_enabled"}},
		{[]string{"null", "{}"}, []string{"public_metadata", "private_metadata", "unsafe_metadata"}},
		{[]string{"[]"}, []string{"phone_numbers", "web3_wallets", "passkeys", "external_accounts", "saml_accounts", "enterprise_accounts"}},
		{[]string{"null", `""`}, []string{"first_name", "last_name"}},
	} {
		for _, f := range g.fields {
			if !rawIs(m[f], g.values) {
				return f
			}
		}
	}
	if !onlyEmail(m["email_addresses"], a.Email) {
		return "email_addresses"
	}
	var createdMS int64
	if json.Unmarshal(m["created_at"], &createdMS) != nil || createdMS <= 0 {
		return "created_at"
	}
	created := time.UnixMilli(createdMS)
	if created.Sub(a.AccountCreatedAt).Abs() > unusedCreatedExact || created.Sub(a.CreatedAt).Abs() > unusedCreatedClose {
		return "created_at"
	}
	if d.auth.isAdmin(User{ID: id, Email: a.Email, Role: metadataRole(m["public_metadata"])}) {
		return "admin"
	}
	return ""
}

// rawIs reports whether raw is one of the JSON values (a missing field is
// none).
func rawIs(raw json.RawMessage, values []string) bool {
	var b bytes.Buffer
	if len(raw) == 0 || json.Compact(&b, raw) != nil {
		return false
	}
	for _, v := range values {
		if b.String() == v {
			return true
		}
	}
	return false
}

// onlyEmail reports whether the account has exactly one address, ours, that
// no other identity is linked to.
func onlyEmail(raw json.RawMessage, email string) bool {
	var list []struct {
		Email    string             `json:"email_address"`
		LinkedTo *[]json.RawMessage `json:"linked_to"`
	}
	return json.Unmarshal(raw, &list) == nil && len(list) == 1 && strings.EqualFold(list[0].Email, email) &&
		list[0].LinkedTo != nil && len(*list[0].LinkedTo) == 0
}
