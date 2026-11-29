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
// it. Only recorded accounts can ever be deleted as unused. One whose email
// an admin ever invited is kept from the start.
func (s *Store) RecordLinkAccount(ctx context.Context, tokenHash []byte, a LinkAccount) error {
	return s.InTx(ctx, func(q *Queries) error {
		if err := lockListenerLinks(ctx, q); err != nil {
			return err
		}
		_, err := q.db.Exec(ctx, `INSERT INTO listener_link_accounts (clerk_user_id, email, account_created_at, link_id)
			VALUES ($1, $2, $3, (SELECT id FROM listener_links WHERE token_hash = $4))`,
			a.ClerkUserID, a.Email, a.AccountCreatedAt, tokenHash)
		if err != nil {
			return fmt.Errorf("record link account: %w", err)
		}
		_, err = q.db.Exec(ctx, `UPDATE listener_link_accounts a SET kept_reason = 'invited'
			WHERE clerk_user_id = $1 AND `+linkAccountInvited, a.ClerkUserID)
		if err != nil {
			return fmt.Errorf("keep recorded account: %w", err)
		}
		return nil
	})
}

const (
	// linkAccountPending: nothing was decided, and no delete call is unresolved.
	linkAccountPending = `a.deleted_at IS NULL AND a.kept_reason IS NULL AND a.delete_started_at IS NULL`
	// linkAccountInvited: an admin invited the email, or a row was bound to
	// the account, at any time: the account stays for good.
	linkAccountInvited = `(EXISTS (SELECT 1 FROM listener_invited_emails e WHERE e.email = a.email)
		OR EXISTS (SELECT 1 FROM listeners l WHERE l.invited_email = a.email OR (NOT l.via_link AND l.email = a.email)
			OR l.clerk_user_id = a.clerk_user_id OR l.invited_user_id = a.clerk_user_id))`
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

// RipeLinkAccounts lists the accounts that have been candidates for wait:
// those never tried first, then the longest ago, so accounts that fail cannot
// hold up the others.
func (q *Queries) RipeLinkAccounts(ctx context.Context, wait time.Duration, limit int) ([]string, error) {
	rows, err := q.db.Query(ctx, `SELECT clerk_user_id FROM listener_link_accounts a
		WHERE `+linkAccountPending+` AND candidate_since <= now() - $1::interval 
		ORDER BY last_attempt_at NULLS FIRST, candidate_since, clerk_user_id LIMIT $2`, wait, limit)
	if err != nil {
		return nil, fmt.Errorf("ripe link accounts: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("ripe link accounts: %w", err)
	}
	return ids, nil
}

// LinkAccountVerdict is what became of a candidate.
type LinkAccountVerdict struct {
	// Gone means Clerk no longer has the account.
	Gone bool
	// Kept is why the account stays for good ("" otherwise).
	Kept string
	// With neither, the account was not deleted and stays a candidate.
}

// DeleteIntent commits that a delete call is about to be made (delete_started_at
// and the audit entry listener.unused_account_deleting), apart from the
// decision's own transaction.
type DeleteIntent func(ctx context.Context) error

// DecideLinkAccount rechecks a ripe candidate under the lock that claims,
// invites, sign-ins and re-grants take, and calls decide (which may delete the
// account) while holding it, so none of them can start using the account
// meanwhile. decide must run intent before it deletes: whatever happens then,
// the account counts as gone until the outcome is known. Its verdict is stored
// (a deletion with its audit entry, in one transaction); its error leaves the
// candidate, or the unresolved intent (see ResolveLinkDelete). Nothing is
// called for an account that is no candidate any more.
func (s *Store) DecideLinkAccount(ctx context.Context, clerkUserID string, wait time.Duration,
	decide func(a LinkAccount, intent DeleteIntent) (LinkAccountVerdict, error)) error {
	return s.InTx(ctx, func(q *Queries) error {
		if err := lockListenerLinks(ctx, q); err != nil {
			return err
		}
		a := LinkAccount{ClerkUserID: clerkUserID}
		// No row lock: the intent is written from another transaction. Every
		// other writer of these rows takes the lock held here.
		err := q.db.QueryRow(ctx, `SELECT email, account_created_at, created_at FROM listener_link_accounts a
			WHERE clerk_user_id = $1 AND `+linkAccountPending+` AND candidate_since <= now() - $2::interval
				AND NOT (`+linkAccountInvited+`) AND `+linkAccountUnused, clerkUserID, wait).
			Scan(&a.Email, &a.AccountCreatedAt, &a.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("decide link account: %w", err)
		}
		started := false
		v, err := decide(a, func(ctx context.Context) error {
			started = true
			return s.startLinkDelete(ctx, a)
		})
		if err != nil {
			return err
		}
		return storeLinkVerdict(ctx, q, a, v, started)
	})
}

// startLinkDelete commits the intent to delete an account.
func (s *Store) startLinkDelete(ctx context.Context, a LinkAccount) error {
	return s.InTx(ctx, func(q *Queries) error {
		tag, err := q.db.Exec(ctx, `UPDATE listener_link_accounts a SET delete_started_at = now(), last_attempt_at = now()
			WHERE clerk_user_id = $1 AND `+linkAccountPending, a.ClerkUserID)
		if err != nil {
			return fmt.Errorf("start link account delete: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return errors.New("start link account delete: not pending any more")
		}
		return q.Audit(ctx, "system", "listener.unused_account_deleting", linkAccountDetail(a), "")
	})
}

func linkAccountDetail(a LinkAccount) map[string]any {
	return map[string]any{"clerk_user_id": a.ClerkUserID, "email": a.Email}
}

// storeLinkVerdict stores what became of an account. A deletion of ours
// (started) is audited with it.
func storeLinkVerdict(ctx context.Context, q *Queries, a LinkAccount, v LinkAccountVerdict, started bool) error {
	kept := nullIfEmpty(v.Kept)
	if v.Gone {
		kept = nil
	}
	_, err := q.db.Exec(ctx, `UPDATE listener_link_accounts SET deleted_at = CASE WHEN $2 THEN now() END, kept_reason = $3,
			delete_started_at = CASE WHEN $2 THEN delete_started_at END, last_attempt_at = now()
		WHERE clerk_user_id = $1`, a.ClerkUserID, v.Gone, kept)
	if err != nil {
		return fmt.Errorf("store link account verdict: %w", err)
	}
	if v.Gone && started {
		return q.Audit(ctx, "system", "listener.unused_account_deleted", linkAccountDetail(a), "")
	}
	return nil
}

// TouchLinkAccount notes a failed attempt, so others are tried first.
func (q *Queries) TouchLinkAccount(ctx context.Context, clerkUserID string) error {
	if _, err := q.db.Exec(ctx, `UPDATE listener_link_accounts SET last_attempt_at = now() WHERE clerk_user_id = $1`, clerkUserID); err != nil {
		return fmt.Errorf("touch link account: %w", err)
	}
	return nil
}

// UnresolvedLinkDeletes lists the accounts whose delete call started at least
// age ago and whose outcome is unknown (a timeout, a shutdown).
func (q *Queries) UnresolvedLinkDeletes(ctx context.Context, age time.Duration, limit int) ([]string, error) {
	rows, err := q.db.Query(ctx, `SELECT clerk_user_id FROM listener_link_accounts
		WHERE delete_started_at <= now() - $1::interval AND deleted_at IS NULL
		ORDER BY last_attempt_at NULLS FIRST, clerk_user_id LIMIT $2`, age, limit)
	if err != nil {
		return nil, fmt.Errorf("unresolved link deletes: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("unresolved link deletes: %w", err)
	}
	return ids, nil
}

// ResolveLinkDelete settles an unresolved delete by reading the account again
// (inspect, under the lock): gone is recorded and audited as deleted; an
// account that is in use by now is kept; any other is a candidate again.
func (s *Store) ResolveLinkDelete(ctx context.Context, clerkUserID string,
	inspect func(a LinkAccount) (LinkAccountVerdict, error)) error {
	return s.InTx(ctx, func(q *Queries) error {
		if err := lockListenerLinks(ctx, q); err != nil {
			return err
		}
		a := LinkAccount{ClerkUserID: clerkUserID}
		var kept *string
		var inUse bool
		err := q.db.QueryRow(ctx, `SELECT email, account_created_at, created_at, kept_reason,
				`+linkAccountInvited+` OR NOT (`+linkAccountUnused+`)
			FROM listener_link_accounts a WHERE clerk_user_id = $1 AND delete_started_at IS NOT NULL AND deleted_at IS NULL`,
			clerkUserID).Scan(&a.Email, &a.AccountCreatedAt, &a.CreatedAt, &kept, &inUse)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("resolve link delete: %w", err)
		}
		v, err := inspect(a)
		if err != nil {
			return err
		}
		switch {
		case kept != nil:
			v.Kept = *kept
		case inUse && v.Kept == "":
			v.Kept = "in use"
		}
		return storeLinkVerdict(ctx, q, a, v, true)
	})
}

// keepLinkAccounts keeps the recorded accounts of an email (or Clerk user)
// for good: an admin invites it. Run under the listener lock.
func keepLinkAccounts(ctx context.Context, q *Queries, email string, userID *string) error {
	_, err := q.db.Exec(ctx, `UPDATE listener_link_accounts a SET kept_reason = 'invited', candidate_since = NULL
		WHERE deleted_at IS NULL AND kept_reason IS NULL AND (email = $1 OR clerk_user_id = $2)`, email, userID)
	if err != nil {
		return fmt.Errorf("keep link accounts: %w", err)
	}
	return nil
}

// accountsAlive fails with ErrAccountGone when one of the accounts was deleted
// as unused since the caller looked it up, or a delete of it was started (it
// may be gone). Run under the listener lock.
func accountsAlive(ctx context.Context, q *Queries, userIDs ...string) error {
	var gone bool
	err := q.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM listener_link_accounts
		WHERE clerk_user_id = ANY($1::text[]) AND (deleted_at IS NOT NULL OR delete_started_at IS NOT NULL))`, append([]string{}, userIDs...)).Scan(&gone)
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
	// Remembered apart from the row, whose invited_email may change.
	if _, err := q.db.Exec(ctx, `INSERT INTO listener_invited_emails VALUES ($1) ON CONFLICT DO NOTHING`, email); err != nil {
		return fmt.Errorf("remember invited email: %w", err)
	}
	return keepLinkAccounts(ctx, q, email, userID)
}
