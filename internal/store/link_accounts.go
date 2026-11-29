package store

import (
	"context"
	"fmt"
	"time"
)

// LinkAccount is a Clerk account that an invite link claim created. These are
// records only: nothing in the app reads them yet (see the migration).
type LinkAccount struct {
	ClerkUserID string
	Email       string
	// AccountCreatedAt is Clerk's creation time.
	AccountCreatedAt time.Time
}

// RecordLinkAccount records an account right after our own create call made
// it: later nothing tells it from an account that existed before.
func (q *Queries) RecordLinkAccount(ctx context.Context, tokenHash []byte, a LinkAccount) error {
	_, err := q.db.Exec(ctx, `INSERT INTO listener_link_accounts (clerk_user_id, email, account_created_at, link_id)
		VALUES ($1, $2, $3, (SELECT id FROM listener_links WHERE token_hash = $4))`,
		a.ClerkUserID, a.Email, a.AccountCreatedAt, tokenHash)
	if err != nil {
		return fmt.Errorf("record link account: %w", err)
	}
	return nil
}

// recordInvite remembers that an admin invited email, bound to userID (nil
// for no account), apart from the row, which may change. Run under the
// listener lock.
func recordInvite(ctx context.Context, q *Queries, email string, userID *string) error {
	if _, err := q.db.Exec(ctx, `INSERT INTO listener_invited_emails VALUES ($1) ON CONFLICT DO NOTHING`, email); err != nil {
		return fmt.Errorf("remember invited email: %w", err)
	}
	if userID == nil {
		return nil
	}
	return recordBound(ctx, q, *userID)
}

// recordBound notes that a listener row was bound to a recorded account.
func recordBound(ctx context.Context, q *Queries, userID string) error {
	_, err := q.db.Exec(ctx, `UPDATE listener_link_accounts SET bound_at = now() WHERE clerk_user_id = $1 AND bound_at IS NULL`, userID)
	if err != nil {
		return fmt.Errorf("record bound account: %w", err)
	}
	return nil
}
