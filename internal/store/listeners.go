package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/baoopn/spotify-tracker/internal/domain"
)

// Listener statuses.
const (
	ListenerInvited = "invited"
	ListenerActive  = "active"
	ListenerRevoked = "revoked"
)

// Listener is one person invited to listen along at /listen.
type Listener struct {
	ID                int64
	Email             string
	Status            string
	ClerkUserID       *string
	ClerkInvitationID *string
	InvitedBy         string
	InvitedAt         time.Time
	AcceptedAt        *time.Time
	RevokedAt         *time.Time
	LastSeenAt        *time.Time
}

// NewListener is a listener to invite.
type NewListener struct {
	Email             string
	InvitedBy         string
	ClerkUserID       *string
	ClerkInvitationID *string
}

var (
	// ErrListenerExists means a live (not revoked) row already has this
	// email or Clerk user.
	ErrListenerExists = errors.New("listener already exists")
	// ErrListenerRevoked means the listener is already revoked.
	ErrListenerRevoked = errors.New("listener already revoked")
	// ErrListenerNotRevoked means there is nothing to re-grant.
	ErrListenerNotRevoked = errors.New("listener is not revoked")
)

const listenerColumns = `id, email, status, clerk_user_id, clerk_invitation_id, invited_by, invited_at,
	accepted_at, revoked_at, last_seen_at`

func scanListener(row pgx.Row) (Listener, error) {
	var l Listener
	err := row.Scan(&l.ID, &l.Email, &l.Status, &l.ClerkUserID, &l.ClerkInvitationID, &l.InvitedBy,
		&l.InvitedAt, &l.AcceptedAt, &l.RevokedAt, &l.LastSeenAt)
	return l, err
}

// listenerErr maps no rows to domain.ErrNotFound and a unique violation to
// ErrListenerExists.
func listenerErr(op string, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrListenerExists
	}
	return fmt.Errorf("%s: %w", op, err)
}

// ListListeners lists listeners: active, then invited, then revoked, each
// newest invitation first (at most 500).
func (q *Queries) ListListeners(ctx context.Context) ([]Listener, error) {
	rows, err := q.db.Query(ctx, `SELECT `+listenerColumns+` FROM listeners
		ORDER BY CASE status WHEN 'active' THEN 0 WHEN 'invited' THEN 1 ELSE 2 END, invited_at DESC, id DESC
		LIMIT 500`)
	if err != nil {
		return nil, fmt.Errorf("list listeners: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Listener, error) { return scanListener(r) })
	if err != nil {
		return nil, fmt.Errorf("list listeners: %w", err)
	}
	if out == nil {
		out = []Listener{}
	}
	return out, nil
}

// GetListener returns one listener, or domain.ErrNotFound.
func (q *Queries) GetListener(ctx context.Context, id int64) (Listener, error) {
	l, err := scanListener(q.db.QueryRow(ctx, `SELECT `+listenerColumns+` FROM listeners WHERE id = $1`, id))
	if err != nil {
		return Listener{}, listenerErr("get listener", err)
	}
	return l, nil
}

// CreateListener adds an invited listener. ErrListenerExists when a live row
// already has the email or Clerk user.
func (q *Queries) CreateListener(ctx context.Context, n NewListener) (Listener, error) {
	l, err := scanListener(q.db.QueryRow(ctx, `INSERT INTO listeners (email, invited_by, clerk_user_id, clerk_invitation_id)
		VALUES ($1, $2, $3, $4) RETURNING `+listenerColumns,
		strings.ToLower(strings.TrimSpace(n.Email)), n.InvitedBy, n.ClerkUserID, n.ClerkInvitationID))
	if err != nil {
		return Listener{}, listenerErr("create listener", err)
	}
	return l, nil
}

// SetListenerInvitation stores a new Clerk invitation ID on a listener still
// invited with email (domain.ErrNotFound otherwise: the invitation went to an
// address that is no longer the row's). The row is the admin's own from then on.
func (q *Queries) SetListenerInvitation(ctx context.Context, id int64, email, invitationID string) (Listener, error) {
	l, err := scanListener(q.db.QueryRow(ctx, `UPDATE listeners SET clerk_invitation_id = $2, link_created = false
		WHERE id = $1 AND status = 'invited' AND email = $3 RETURNING `+listenerColumns, id, invitationID, email))
	if err != nil {
		return Listener{}, listenerErr("set listener invitation", err)
	}
	return l, nil
}

// RevokeListener revokes a listener and ends its invite links:
// domain.ErrNotFound when there is no such row, ErrListenerRevoked when it is
// already revoked.
func (s *Store) RevokeListener(ctx context.Context, id int64) (Listener, error) {
	var out Listener
	err := s.InTx(ctx, func(q *Queries) error {
		if err := lockListenerLinks(ctx, q); err != nil {
			return err
		}
		l, err := scanListener(q.db.QueryRow(ctx, `UPDATE listeners SET status = 'revoked', revoked_at = now()
			WHERE id = $1 AND status <> 'revoked' RETURNING `+listenerColumns, id))
		if errors.Is(err, pgx.ErrNoRows) {
			if _, gerr := q.GetListener(ctx, id); gerr != nil {
				return gerr
			}
			return ErrListenerRevoked
		}
		if err != nil {
			return listenerErr("revoke listener", err)
		}
		out = l
		return cancelLinksOf(ctx, q, id)
	})
	return out, err
}

// Regrant says how a revoked listener comes back.
type Regrant struct {
	// Active keeps the row's Clerk user and acceptance. Otherwise the row is
	// invited again, bound to ClerkUserID (nil for none), with the new
	// invitation.
	Active                         bool
	ClerkUserID, ClerkInvitationID *string
}

// RegrantListener brings a revoked listener back on the same row. It is the
// only way back for a revoked person: the row stops being link-created and
// its links end. domain.ErrNotFound, ErrListenerNotRevoked, or
// ErrListenerExists when a live row has the email or Clerk user.
func (s *Store) RegrantListener(ctx context.Context, id int64, g Regrant) (Listener, error) {
	var out Listener
	err := s.InTx(ctx, func(q *Queries) error {
		if err := lockListenerLinks(ctx, q); err != nil {
			return err
		}
		sql, args := `UPDATE listeners SET status = 'active', revoked_at = NULL, via_link = false, link_created = false
			WHERE id = $1 AND status = 'revoked' RETURNING `, []any{id}
		if !g.Active {
			sql, args = `UPDATE listeners SET status = 'invited', revoked_at = NULL, accepted_at = NULL, via_link = false, link_created = false,
					clerk_user_id = $2, clerk_invitation_id = $3
				WHERE id = $1 AND status = 'revoked' RETURNING `, []any{id, g.ClerkUserID, g.ClerkInvitationID}
		}
		l, err := scanListener(q.db.QueryRow(ctx, sql+listenerColumns, args...))
		if errors.Is(err, pgx.ErrNoRows) {
			if _, gerr := q.GetListener(ctx, id); gerr != nil {
				return gerr
			}
			return ErrListenerNotRevoked
		}
		if err != nil {
			return listenerErr("regrant listener", err)
		}
		out = l
		return cancelLinksOf(ctx, q, id)
	})
	return out, err
}

// ListenerForUser finds the live listener row for a signed-in Clerk user:
// the row bound to clerkUserID, else an unbound row invited with email. An
// empty clerkUserID matches by email alone (bound or not), for duplicate
// checks; an empty email matches by user ID alone. domain.ErrNotFound when
// there is none.
func (q *Queries) ListenerForUser(ctx context.Context, clerkUserID, email string) (Listener, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	l, err := scanListener(q.db.QueryRow(ctx, `SELECT `+listenerColumns+` FROM listeners
		WHERE status <> 'revoked' AND (
			($1 <> '' AND clerk_user_id = $1) OR
			($2 <> '' AND email = $2 AND ($1 = '' OR clerk_user_id IS NULL)))
		ORDER BY (clerk_user_id = $1) DESC NULLS LAST, id DESC LIMIT 1`, clerkUserID, email))
	if err != nil {
		return Listener{}, listenerErr("listener for user", err)
	}
	return l, nil
}

// AcceptListener marks an invited listener active for clerkUserID, signed in
// with the verified email, and ends its invite links (the claimed one is
// used). accepted is false, and the current row is returned, when it may not
// be accepted: no longer invited, bound to another user, now invited with
// another email (a claim changed it), or link-created and either
//   - its link is cancelled, expired or claimed with another email, with no
//     invitation emailed since, or
//   - the user or the email was revoked before (even under another email).
func (s *Store) AcceptListener(ctx context.Context, id int64, clerkUserID, email string) (Listener, bool, error) {
	var out Listener
	accepted := false
	email = strings.ToLower(strings.TrimSpace(email))
	err := s.InTx(ctx, func(q *Queries) error {
		if err := lockListenerLinks(ctx, q); err != nil {
			return err
		}
		l, err := scanListener(q.db.QueryRow(ctx, `UPDATE listeners l
			SET status = 'active', clerk_user_id = $2, accepted_at = now(), last_seen_at = now()
			WHERE id = $1 AND status = 'invited' AND (clerk_user_id = $2 OR (clerk_user_id IS NULL AND email = $3))
				AND (NOT via_link OR (
					NOT EXISTS (SELECT 1 FROM listeners r WHERE r.status = 'revoked'
						AND (r.clerk_user_id = $2 OR r.email IN (l.email, $3)))
					AND (clerk_invitation_id IS NOT NULL OR EXISTS (SELECT 1 FROM listener_links k
						WHERE k.listener_id = l.id AND k.claimed_email = l.email AND `+linkOpen+`))))
			RETURNING `+listenerColumns, id, clerkUserID, email))
		if errors.Is(err, pgx.ErrNoRows) {
			out, err = q.GetListener(ctx, id)
			return err
		}
		if err != nil {
			return listenerErr("accept listener", err)
		}
		out, accepted = l, true
		// The claimed link is used; any other open link of the row is over.
		_, err = q.db.Exec(ctx, `UPDATE listener_links SET
				used_at = CASE WHEN claimed_email = $2 THEN now() END,
				cancelled_at = CASE WHEN claimed_email = $2 THEN NULL ELSE now() END
			WHERE listener_id = $1 AND `+linkOpen, id, l.Email)
		if err != nil {
			return fmt.Errorf("end listener links: %w", err)
		}
		return nil
	})
	return out, accepted, err
}

// TouchListener records that a listener was seen, at most every 5 minutes.
func (q *Queries) TouchListener(ctx context.Context, id int64) error {
	_, err := q.db.Exec(ctx, `UPDATE listeners SET last_seen_at = now()
		WHERE id = $1 AND (last_seen_at IS NULL OR last_seen_at < now() - interval '5 minutes')`, id)
	if err != nil {
		return fmt.Errorf("touch listener: %w", err)
	}
	return nil
}
