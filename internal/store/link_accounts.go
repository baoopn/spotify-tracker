package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrAccountGone means a Clerk account was just deleted as unused: the caller
// looked it up before that and must start again.
var ErrAccountGone = errors.New("the account was just deleted")

// LinkAccount is a Clerk account that an invite link claim created.
type LinkAccount struct {
	ClerkUserID string
	Email       string
	// AccountCreatedAt is Clerk's creation time, CreatedAt ours.
	AccountCreatedAt, CreatedAt time.Time
}

// RecordLinkAccount records an account right after our own create call made
// it. Only recorded accounts can ever be deleted as unused.
func (q *Queries) RecordLinkAccount(ctx context.Context, tokenHash []byte, a LinkAccount) error {
	_, err := q.db.Exec(ctx, `INSERT INTO listener_link_accounts (clerk_user_id, email, account_created_at, link_id)
		VALUES ($1, $2, $3, (SELECT id FROM listener_links WHERE token_hash = $4))`,
		a.ClerkUserID, a.Email, a.AccountCreatedAt, tokenHash)
	if err != nil {
		return fmt.Errorf("record link account: %w", err)
	}
	return nil
}

const (
	linkAccountPending = `a.deleted_at IS NULL AND a.kept_reason IS NULL`
	// linkAccountInvited: an admin invited the email, or a row was bound to
	// the account, at any time: the account stays for good.
	linkAccountInvited = `EXISTS (SELECT 1 FROM listeners l WHERE l.invited_email = a.email
		OR l.clerk_user_id = a.clerk_user_id OR l.invited_user_id = a.clerk_user_id)`
	// linkAccountUnused: no live listener has the email or the account, other
	// than a pending row that only links made, and no link that could let the
	// email in (claimed with it, or for a row with it) is open or ended less
	// than an hour ago. Such a row with all its links ended is never accepted.
	linkAccountUnused = `NOT EXISTS (SELECT 1 FROM listeners l WHERE l.status IN ('invited', 'active')
			AND (l.email = a.email OR l.clerk_user_id = a.clerk_user_id) AND NOT (` + linksOnlyRow + `))
		AND NOT EXISTS (SELECT 1 FROM listener_links k LEFT JOIN listeners r ON r.id = k.listener_id
			WHERE (k.claimed_email = a.email OR r.email = a.email)
				AND COALESCE(k.used_at, LEAST(k.cancelled_at, k.expires_at)) > now() - interval '1 hour')`
)

// MarkLinkAccounts updates which recorded accounts are candidates for
// deletion (and since when), and keeps those an admin invited.
func (s *Store) MarkLinkAccounts(ctx context.Context) error {
	return s.InTx(ctx, func(q *Queries) error {
		if err := lockListenerLinks(ctx, q); err != nil {
			return err
		}
		for _, sql := range []string{
			`UPDATE listener_link_accounts a SET kept_reason = 'invited' WHERE ` + linkAccountPending + ` AND ` + linkAccountInvited,
			`UPDATE listener_link_accounts a SET candidate_since = NULL WHERE ` + linkAccountPending + `
				AND candidate_since IS NOT NULL AND NOT (` + linkAccountUnused + `)`,
			`UPDATE listener_link_accounts a SET candidate_since = now() WHERE ` + linkAccountPending + `
				AND candidate_since IS NULL AND ` + linkAccountUnused,
		} {
			if _, err := q.db.Exec(ctx, sql); err != nil {
				return fmt.Errorf("mark link accounts: %w", err)
			}
		}
		return nil
	})
}

// RipeLinkAccounts lists the accounts that have been candidates for wait,
// oldest first.
func (q *Queries) RipeLinkAccounts(ctx context.Context, wait time.Duration, limit int) ([]string, error) {
	rows, err := q.db.Query(ctx, `SELECT clerk_user_id FROM listener_link_accounts a
		WHERE `+linkAccountPending+` AND candidate_since <= now() - $1::interval ORDER BY candidate_since, clerk_user_id LIMIT $2`, wait, limit)
	if err != nil {
		return nil, fmt.Errorf("ripe link accounts: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("ripe link accounts: %w", err)
	}
	return ids, nil
}

// LinkAccountVerdict is what became of a candidate. The zero value leaves it
// as it is.
type LinkAccountVerdict struct {
	// Gone means Clerk no longer has the account.
	Gone bool
	// Kept is why the account stays for good ("" otherwise).
	Kept string
}

// DecideLinkAccount rechecks a ripe candidate under the lock that claims,
// invites and re-grants take, and calls decide (which may delete the account)
// while holding it, so none of them can start using the account meanwhile.
// decide's verdict is stored; its error leaves the candidate for the next run.
// Nothing is called for an account that is no candidate any more.
func (s *Store) DecideLinkAccount(ctx context.Context, clerkUserID string, wait time.Duration,
	decide func(ctx context.Context, a LinkAccount) (LinkAccountVerdict, error)) error {
	return s.InTx(ctx, func(q *Queries) error {
		if err := lockListenerLinks(ctx, q); err != nil {
			return err
		}
		a := LinkAccount{ClerkUserID: clerkUserID}
		err := q.db.QueryRow(ctx, `SELECT email, account_created_at, created_at FROM listener_link_accounts a
			WHERE clerk_user_id = $1 AND `+linkAccountPending+` AND candidate_since <= now() - $2::interval
				AND NOT (`+linkAccountInvited+`) AND `+linkAccountUnused+` FOR UPDATE`, clerkUserID, wait).
			Scan(&a.Email, &a.AccountCreatedAt, &a.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("decide link account: %w", err)
		}
		v, err := decide(ctx, a)
		if err != nil {
			return err
		}
		_, err = q.db.Exec(ctx, `UPDATE listener_link_accounts SET deleted_at = CASE WHEN $2 THEN now() END, kept_reason = $3
			WHERE clerk_user_id = $1`, clerkUserID, v.Gone, nullIfEmpty(v.Kept))
		if err != nil {
			return fmt.Errorf("store link account verdict: %w", err)
		}
		return nil
	})
}

// keepLinkAccounts keeps the recorded accounts of an email (or Clerk user)
// for good: an admin invites it. Run under the listener lock.
func keepLinkAccounts(ctx context.Context, q *Queries, email string, userID *string) error {
	_, err := q.db.Exec(ctx, `UPDATE listener_link_accounts a SET kept_reason = 'invited', candidate_since = NULL
		WHERE `+linkAccountPending+` AND (email = $1 OR clerk_user_id = $2)`, email, userID)
	if err != nil {
		return fmt.Errorf("keep link accounts: %w", err)
	}
	return nil
}

// accountsAlive fails with ErrAccountGone when one of the accounts was deleted
// as unused since the caller looked it up. Run under the listener lock.
func accountsAlive(ctx context.Context, q *Queries, userIDs ...string) error {
	var gone bool
	err := q.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM listener_link_accounts
		WHERE clerk_user_id = ANY($1::text[]) AND deleted_at IS NOT NULL)`, append([]string{}, userIDs...)).Scan(&gone)
	if err != nil {
		return fmt.Errorf("check accounts: %w", err)
	}
	if gone {
		return ErrAccountGone
	}
	return nil
}

// adminInvites is run under the listener lock when an admin invites email,
// bound to userID (nil for no account).
func adminInvites(ctx context.Context, q *Queries, email string, userID *string) error {
	if userID != nil {
		if err := accountsAlive(ctx, q, *userID); err != nil {
			return err
		}
	}
	return keepLinkAccounts(ctx, q, email, userID)
}
