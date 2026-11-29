package settings

import (
	"context"
	"fmt"
)

const keyInviteEmail = "invite_email"

// InviteEmail is the admin's listen-along invite email: plain text, with the
// placeholders {email} and {site}.
type InviteEmail struct {
	Subject string `json:"subject"`
	Heading string `json:"heading"`
	Message string `json:"message"`
	Button  string `json:"button"`
}

// InviteEmail returns the saved invite email (ErrNotFound if never saved or
// reset).
func (s *Store) InviteEmail(ctx context.Context) (InviteEmail, error) {
	st, _, err := load[InviteEmail](ctx, s, keyInviteEmail)
	return st.Data, err
}

// SaveInviteEmail stores the invite email.
func (s *Store) SaveInviteEmail(ctx context.Context, actor string, v InviteEmail) error {
	return save(ctx, s, keyInviteEmail, actor, stored[InviteEmail]{Data: v})
}

// DeleteInviteEmail goes back to the default. Nothing saved is not an error.
func (s *Store) DeleteInviteEmail(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM settings WHERE key = $1`, keyInviteEmail); err != nil {
		return fmt.Errorf("delete setting %s: %w", keyInviteEmail, err)
	}
	return nil
}
