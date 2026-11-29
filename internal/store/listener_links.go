package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/baoopn/spotify-tracker/internal/domain"
)

var (
	// ErrLinkInvalid means a link token is unknown, expired, cancelled, used
	// or out of claims (callers must not tell these apart).
	ErrLinkInvalid = errors.New("invite link is not valid")
	// ErrLinkEmail means the email may not claim a link, for any reason.
	ErrLinkEmail = errors.New("email cannot claim an invite link")
	// ErrLinkNotOpen means the link already ended.
	ErrLinkNotOpen = errors.New("invite link is not open")
	// ErrTooManyLinks means too many links are open; nothing was stored.
	ErrTooManyLinks = errors.New("too many open invite links")
	// ErrListenerWasRevoked means the person has a revoked row: Re-grant is
	// the only way back.
	ErrListenerWasRevoked = errors.New("listener was revoked before")
	// ErrListenerNotPending means the listener is not waiting to accept.
	ErrListenerNotPending = errors.New("listener is not pending")
)

// listenerLinkLockKey serializes everything that decides who a link lets in
// ("lstlink" as an int64): creating, claiming and cancelling links, and
// accepting, revoking and re-granting listeners. These are rare, so one lock
// keeps the rules simple to reason about.
const listenerLinkLockKey int64 = 0x6c73746c696e6b

func lockListenerLinks(ctx context.Context, q *Queries) error {
	if _, err := q.db.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, listenerLinkLockKey); err != nil {
		return fmt.Errorf("lock listener links: %w", err)
	}
	// A row an older instance wrote during a rolling deploy has no
	// invited_email: an admin invited its email.
	_, err := q.db.Exec(ctx, `WITH old AS (
			UPDATE listeners SET invited_email = email, invited_user_id = clerk_user_id
			WHERE NOT via_link AND invited_email IS NULL RETURNING email)
		INSERT INTO listener_invited_emails SELECT DISTINCT email FROM old ON CONFLICT DO NOTHING`)
	if err != nil {
		return fmt.Errorf("backfill invited emails: %w", err)
	}
	return nil
}

// ListenerLink is an invite link (its token is never stored).
type ListenerLink struct {
	ID         int64   `json:"id"`
	Label      *string `json:"label"`
	ListenerID *int64  `json:"listener_id"`
	// Email is the address the last claim gave (unproven until used).
	Email *string `json:"email"`
	// Status is open, claimed, used, cancelled or expired.
	Status    string     `json:"status"`
	CreatedBy string     `json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at"`
}

// NewListenerLink is a link to create.
type NewListenerLink struct {
	TokenHash []byte
	Label     string // "" for none
	// ListenerID ties the link to a pending (invited) listener.
	ListenerID *int64
	CreatedBy  string
	TTL        time.Duration
}

// linkOpen is the condition of a link that can still be claimed or used.
const linkOpen = `used_at IS NULL AND cancelled_at IS NULL AND expires_at > now()`

// linksOnlyRow is the condition of a pending row (listeners l) whose access
// exists only through its links: never accepted or bound, with no invitation,
// and no admin ever invited it.
const linksOnlyRow = `l.status = 'invited' AND l.via_link AND l.invited_email IS NULL
	AND l.clerk_user_id IS NULL AND l.clerk_invitation_id IS NULL AND l.accepted_at IS NULL`

const listenerLinkColumns = `id, label, listener_id, claimed_email,
	CASE WHEN used_at IS NOT NULL THEN 'used' WHEN cancelled_at IS NOT NULL THEN 'cancelled'
		WHEN expires_at <= now() THEN 'expired' WHEN claimed_email IS NOT NULL THEN 'claimed' ELSE 'open' END,
	created_by, created_at, expires_at, used_at`

func scanListenerLink(row pgx.Row) (ListenerLink, error) {
	var l ListenerLink
	err := row.Scan(&l.ID, &l.Label, &l.ListenerID, &l.Email, &l.Status, &l.CreatedBy, &l.CreatedAt, &l.ExpiresAt, &l.UsedAt)
	l.CreatedAt, l.ExpiresAt = l.CreatedAt.UTC(), l.ExpiresAt.UTC()
	if l.UsedAt != nil {
		t := l.UsedAt.UTC()
		l.UsedAt = &t
	}
	return l, err
}

// CreateListenerLink adds a link. With a ListenerID the row must be invited
// (domain.ErrNotFound, ErrListenerNotPending), never revoked before
// (ErrListenerWasRevoked), and its earlier open links are cancelled. ErrTooManyLinks when maxOpen links are open already.
func (s *Store) CreateListenerLink(ctx context.Context, n NewListenerLink, maxOpen int) (ListenerLink, error) {
	var out ListenerLink
	err := s.InTx(ctx, func(q *Queries) error {
		if err := lockListenerLinks(ctx, q); err != nil {
			return err
		}
		if n.ListenerID != nil {
			var status, email, user string
			err := q.db.QueryRow(ctx, `SELECT status, email, COALESCE(clerk_user_id, '') FROM listeners WHERE id = $1 FOR UPDATE`,
				*n.ListenerID).Scan(&status, &email, &user)
			if err != nil {
				return listenerErr("link listener", err)
			}
			if status != ListenerInvited {
				return ErrListenerNotPending
			}
			if revoked, err := q.WasRevoked(ctx, email, user); err != nil {
				return err
			} else if revoked {
				return ErrListenerWasRevoked // no claim of it could succeed
			}
			if err := cancelLinksOf(ctx, q, *n.ListenerID); err != nil {
				return err
			}
		}
		var open int
		if err := q.db.QueryRow(ctx, `SELECT COUNT(*) FROM listener_links WHERE `+linkOpen).Scan(&open); err != nil {
			return fmt.Errorf("count listener links: %w", err)
		}
		if open >= maxOpen {
			return ErrTooManyLinks
		}
		l, err := scanListenerLink(q.db.QueryRow(ctx, `INSERT INTO listener_links (token_hash, label, listener_id, created_by, expires_at)
			VALUES ($1, $2, $3, $4, now() + $5::interval) RETURNING `+listenerLinkColumns,
			n.TokenHash, nullIfEmpty(n.Label), n.ListenerID, n.CreatedBy, n.TTL))
		if err != nil {
			return fmt.Errorf("insert listener link: %w", err)
		}
		out = l
		return nil
	})
	return out, err
}

// cancelLinksOf cancels the open links of a listener.
func cancelLinksOf(ctx context.Context, q *Queries, listenerID int64) error {
	if _, err := q.db.Exec(ctx, `UPDATE listener_links SET cancelled_at = now() WHERE listener_id = $1 AND `+linkOpen, listenerID); err != nil {
		return fmt.Errorf("cancel listener links: %w", err)
	}
	return nil
}

// ListListenerLinks lists links, newest first (at most 200).
func (q *Queries) ListListenerLinks(ctx context.Context) ([]ListenerLink, error) {
	rows, err := q.db.Query(ctx, `SELECT `+listenerLinkColumns+` FROM listener_links ORDER BY created_at DESC, id DESC LIMIT 200`)
	if err != nil {
		return nil, fmt.Errorf("list listener links: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ListenerLink, error) { return scanListenerLink(r) })
	if err != nil {
		return nil, fmt.Errorf("list listener links: %w", err)
	}
	if out == nil {
		out = []ListenerLink{}
	}
	return out, nil
}

// CancelListenerLink cancels an open or claimed link: domain.ErrNotFound, or
// ErrLinkNotOpen when it already ended (so a used link changes nothing).
func (s *Store) CancelListenerLink(ctx context.Context, id int64) (ListenerLink, error) {
	var out ListenerLink
	err := s.InTx(ctx, func(q *Queries) error {
		if err := lockListenerLinks(ctx, q); err != nil {
			return err
		}
		l, err := scanListenerLink(q.db.QueryRow(ctx, `UPDATE listener_links SET cancelled_at = now()
			WHERE id = $1 AND `+linkOpen+` RETURNING `+listenerLinkColumns, id))
		if errors.Is(err, pgx.ErrNoRows) {
			var found bool
			if err := q.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM listener_links WHERE id = $1)`, id).Scan(&found); err != nil {
				return fmt.Errorf("find listener link: %w", err)
			}
			if !found {
				return domain.ErrNotFound
			}
			return ErrLinkNotOpen
		}
		if err != nil {
			return fmt.Errorf("cancel listener link: %w", err)
		}
		out = l
		return nil
	})
	return out, err
}

// LinkClaim is an unproven email someone with a link gave, and what Clerk
// knows about it.
type LinkClaim struct {
	TokenHash []byte
	Email     string
	// UserIDs and Emails are the Clerk accounts that have the email, and
	// every address of those accounts.
	UserIDs, Emails []string
	// Refuse is set when the email may not be used for another reason (an
	// admin or a banned account). The attempt still counts.
	Refuse bool
}

// ClaimedLink is the result of a claim.
type ClaimedLink struct {
	LinkID, ListenerID int64
	// Again is true for a repeat of the link's current email.
	Again bool
	// OldInvitationID is the row's Clerk invitation, now replaced by the
	// link: the caller revokes it.
	OldInvitationID *string
}

// openLink is a link found by its token.
type openLink struct {
	id         int64
	listenerID *int64
	email      *string
	claims     int
	createdBy  string
}

// claimable reports whether email may claim the link now.
func (l openLink) claimable(email string, maxClaims int) bool {
	return l.claims < maxClaims || (l.email != nil && *l.email == email)
}

// findOpenLink finds an open link whose listener, if any, is still pending.
func findOpenLink(ctx context.Context, q *Queries, hash []byte, lock string) (openLink, error) {
	var l openLink
	err := q.db.QueryRow(ctx, `SELECT id, listener_id, claimed_email, claims, created_by FROM listener_links k
		WHERE token_hash = $1 AND `+linkOpen+` AND (listener_id IS NULL OR
			EXISTS (SELECT 1 FROM listeners l WHERE l.id = k.listener_id AND l.status = 'invited'))`+lock, hash).
		Scan(&l.id, &l.listenerID, &l.email, &l.claims, &l.createdBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return l, ErrLinkInvalid
	}
	if err != nil {
		return l, fmt.Errorf("find listener link: %w", err)
	}
	return l, nil
}

// LinkClaimable reports (ErrLinkInvalid or nil) whether email could claim the
// link with this token, before anything else is asked about the email.
func (q *Queries) LinkClaimable(ctx context.Context, hash []byte, email string, maxClaims int) error {
	l, err := findOpenLink(ctx, q, hash, "")
	if err == nil && !l.claimable(email, maxClaims) {
		return ErrLinkInvalid
	}
	return err
}

// ClaimListenerLink gives the link's pending listener row the claimed email,
// creating the row on the first claim, or taking over the pending row an ended
// link left with that email (see endedRow). It accepts nothing and marks nothing
// used: the row becomes a listener only in AcceptListener, after a sign-in
// with that email. ErrLinkInvalid for a link that cannot be claimed
// (maxClaims counts every attempt with another email, refused ones too), and
// ErrLinkEmail when the email or its accounts are revoked or belong to
// another live listener (or c.Refuse). ErrAccountGone when an account of it
// was just deleted as unused.
func (s *Store) ClaimListenerLink(ctx context.Context, c LinkClaim, maxClaims int) (ClaimedLink, error) {
	return s.claimLink(ctx, c, maxClaims, false)
}

// errCheckOnly rolls a claim back after a successful check.
var errCheckOnly = errors.New("check only")

// CheckListenerClaim reports what ClaimListenerLink would answer, without
// claiming. A refused attempt still counts.
func (s *Store) CheckListenerClaim(ctx context.Context, c LinkClaim, maxClaims int) error {
	_, err := s.claimLink(ctx, c, maxClaims, true)
	return err
}

func (s *Store) claimLink(ctx context.Context, c LinkClaim, maxClaims int, check bool) (ClaimedLink, error) {
	var out ClaimedLink
	refused := false
	err := s.InTx(ctx, func(q *Queries) error {
		if err := lockListenerLinks(ctx, q); err != nil {
			return err
		}
		l, err := findOpenLink(ctx, q, c.TokenHash, " FOR UPDATE OF k")
		if err != nil {
			return err
		}
		if !l.claimable(c.Email, maxClaims) {
			return ErrLinkInvalid
		}
		out.LinkID, out.Again = l.id, l.email != nil && *l.email == c.Email
		dead, err := endedRow(ctx, q, c.Email, l.listenerID)
		if err != nil {
			return err
		}
		if refused, err = claimRefused(ctx, q, c, l.listenerID, dead); err != nil {
			return err
		}
		if refused {
			// Committed: refused attempts count, so a link cannot be used to
			// probe many emails.
			_, err := q.db.Exec(ctx, `UPDATE listener_links SET claims = claims + 1 WHERE id = $1`, l.id)
			return err
		}
		if err := accountsAlive(ctx, q, c.UserIDs...); err != nil {
			return err
		}
		if err := claimRow(ctx, q, c.Email, l, dead, &out); err != nil {
			return err
		}
		if check {
			return errCheckOnly
		}
		// The email's account is in use again: the wait starts over.
		if _, err := q.db.Exec(ctx, `UPDATE listener_link_accounts SET candidate_since = NULL
			WHERE email = $1 AND candidate_since IS NOT NULL AND deleted_at IS NULL`, c.Email); err != nil {
			return fmt.Errorf("claimed account: %w", err)
		}
		_, err = q.db.Exec(ctx, `UPDATE listener_links SET listener_id = $2, claimed_email = $3,
			claims = claims + CASE WHEN claimed_email = $3 THEN 0 ELSE 1 END WHERE id = $1`, l.id, out.ListenerID, c.Email)
		if err != nil {
			return fmt.Errorf("claim listener link: %w", err)
		}
		return nil
	})
	switch {
	case errors.Is(err, errCheckOnly):
		return ClaimedLink{}, nil
	case errors.Is(err, ErrListenerExists): // an admin invited the email meanwhile
		return ClaimedLink{}, ErrLinkEmail
	case err != nil:
		return ClaimedLink{}, err
	case refused:
		return ClaimedLink{}, ErrLinkEmail
	}
	return out, nil
}

// endedRow finds (and locks) the pending row with email that links made and
// then left: never accepted or bound, no admin ever invited it (invited_email),
// and all its links have ended. nil for none.
func endedRow(ctx context.Context, q *Queries, email string, own *int64) (*int64, error) {
	var id int64
	err := q.db.QueryRow(ctx, `SELECT id FROM listeners l
		WHERE email = $1 AND `+linksOnlyRow+`
			AND id IS DISTINCT FROM $2::bigint
			AND NOT EXISTS (SELECT 1 FROM listener_links k WHERE k.listener_id = l.id AND `+linkOpen+`)
		FOR UPDATE`, email, own).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find ended listener: %w", err)
	}
	return &id, nil
}

// claimRefused reports whether the email (or an account that has it) may not
// be used: revoked before, or a live listener other than own and dead.
func claimRefused(ctx context.Context, q *Queries, c LinkClaim, own, dead *int64) (bool, error) {
	if c.Refuse {
		return true, nil
	}
	emails := append([]string{c.Email}, c.Emails...)
	var refused bool
	err := q.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM listeners
		WHERE (email = ANY($1::text[]) OR clerk_user_id = ANY($2::text[]))
			AND (status = 'revoked' OR (id IS DISTINCT FROM $3::bigint AND id IS DISTINCT FROM $4::bigint)))`,
		emails, append([]string{}, c.UserIDs...), own, dead).Scan(&refused)
	if err != nil {
		return false, fmt.Errorf("check claimed email: %w", err)
	}
	return refused, nil
}

// claimRow creates, takes over (dead) or updates the link's listener row.
func claimRow(ctx context.Context, q *Queries, email string, l openLink, dead *int64, out *ClaimedLink) error {
	if l.listenerID == nil && dead != nil {
		out.ListenerID = *dead // it has this email already
		return nil
	}
	if l.listenerID == nil {
		err := q.db.QueryRow(ctx, `INSERT INTO listeners (email, invited_by, via_link)
			VALUES ($1, $2, true) RETURNING id`,
			email, l.createdBy).Scan(&out.ListenerID)
		if err != nil {
			return listenerErr("create claimed listener", err)
		}
		return nil
	}
	if dead != nil {
		// The link has a row of its own: keep that one person. The ended links
		// move to it (they stay ended) and the row they left goes.
		if _, err := q.db.Exec(ctx, `UPDATE listener_links SET listener_id = $2 WHERE listener_id = $1`, *dead, *l.listenerID); err != nil {
			return fmt.Errorf("move ended links: %w", err)
		}
		if _, err := q.db.Exec(ctx, `DELETE FROM listeners WHERE id = $1`, *dead); err != nil {
			return fmt.Errorf("delete ended listener: %w", err)
		}
	}
	// A repeat changes nothing: an invitation an admin sent since stays.
	// The same email on the link's first claim keeps what the row was; another
	// one came from the link, unless it is the email the admin invited, which
	// gets the admin's invite back (with its account, if it had one). Its
	// emailed invitation is gone then, but it is accepted after a sign-in with
	// that email, link or no link.
	err := q.db.QueryRow(ctx, `UPDATE listeners l SET email = $2,
			via_link = CASE WHEN l.email = $2 THEN l.via_link ELSE l.invited_email IS DISTINCT FROM $2 END,
			clerk_user_id = CASE WHEN l.email = $2 THEN l.clerk_user_id WHEN l.invited_email = $2 THEN l.invited_user_id END,
			clerk_invitation_id = CASE WHEN $3 AND l.email = $2 THEN l.clerk_invitation_id END
		FROM (SELECT id, email, clerk_invitation_id FROM listeners WHERE id = $1 FOR UPDATE) old
		WHERE l.id = old.id AND l.status = 'invited'
		RETURNING l.id, CASE WHEN $3 AND old.email = $2 THEN NULL ELSE old.clerk_invitation_id END`,
		*l.listenerID, email, out.Again).Scan(&out.ListenerID, &out.OldInvitationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrLinkInvalid
	}
	if err != nil {
		return listenerErr("update claimed listener", err)
	}
	return nil
}

// PruneListenerLinks deletes links that ended (used, cancelled or expired)
// more than age ago, and the pending rows only links made whose links are then
// all gone. It returns how many links and rows were deleted.
func (s *Store) PruneListenerLinks(ctx context.Context, age time.Duration) (links, rows int64, err error) {
	err = s.InTx(ctx, func(q *Queries) error {
		if err := lockListenerLinks(ctx, q); err != nil {
			return err
		}
		tag, err := q.db.Exec(ctx, `DELETE FROM listener_links WHERE COALESCE(used_at, LEAST(cancelled_at, expires_at)) < $1`,
			time.Now().Add(-age))
		if err != nil {
			return fmt.Errorf("prune listener links: %w", err)
		}
		links = tag.RowsAffected()
		tag, err = q.db.Exec(ctx, `DELETE FROM listeners l WHERE `+linksOnlyRow+`
			AND NOT EXISTS (SELECT 1 FROM listener_links k WHERE k.listener_id = l.id)`)
		if err != nil {
			return fmt.Errorf("prune left listeners: %w", err)
		}
		rows = tag.RowsAffected()
		return nil
	})
	return links, rows, err
}
