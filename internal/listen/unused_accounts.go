package listen

import (
	"context"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/baoopn/spotify-tracker/internal/logging"
	"github.com/baoopn/spotify-tracker/internal/platform/redisx"
	"github.com/baoopn/spotify-tracker/internal/store"
)

// Limits of deleting unused accounts.
const (
	// UnusedAccountWait is how long an account must have been a candidate, so
	// someone in the middle of signing in is not hit.
	UnusedAccountWait = time.Hour
	// UnusedAccountsPerRun caps the deletions of one run.
	UnusedAccountsPerRun = 20
	unusedCandidates     = 100
	unusedMaxErrors      = 3 // consecutive
	// unusedStepTimeout bounds one account: Clerk is asked while the lock that
	// claims take is held.
	unusedStepTimeout = 10 * time.Second
	unusedRunTimeout  = 10 * time.Minute
	unusedLockTTL     = 15 * time.Minute
)

// accountDirectory reads and deletes Clerk accounts (implemented by
// *admin.LinkDirectory).
type accountDirectory interface {
	// InspectUnused reads the account now. keep is why it must stay ("" when
	// every condition for deleting it holds), gone means Clerk no longer has
	// it. An error means Clerk could not be read: nothing is decided.
	InspectUnused(ctx context.Context, a store.LinkAccount) (keep string, gone bool, err error)
	// DeleteUnused deletes the account; gone reports that Clerk had it no
	// longer.
	DeleteUnused(ctx context.Context, clerkUserID string) (gone bool, err error)
}

// accountStore keeps the records of created accounts (implemented by
// *store.Store).
type accountStore interface {
	MarkLinkAccounts(ctx context.Context) error
	RipeLinkAccounts(ctx context.Context, wait time.Duration, limit int) ([]string, error)
	DecideLinkAccount(ctx context.Context, clerkUserID string, wait time.Duration,
		decide func(ctx context.Context, a store.LinkAccount) (store.LinkAccountVerdict, error)) error
	Audit(ctx context.Context, actor, action string, detail any, ip string) error
}

// AccountSweeper deletes the Clerk accounts that link claims created and
// nobody ever used. The Clerk instance may serve other apps, so it fails
// closed: only accounts our own create call made are ever considered, and any
// doubt keeps them.
type AccountSweeper struct {
	db    accountStore
	clerk accountDirectory
	kv    syncKV
	on    bool
	log   *slog.Logger
}

// NewAccountSweeper builds a sweeper. enabled is
// LISTEN_DELETE_UNUSED_ACCOUNTS: when false nothing is ever deleted.
func NewAccountSweeper(db accountStore, rdb *redis.Client, clerk accountDirectory, enabled bool, log *slog.Logger) *AccountSweeper {
	return &AccountSweeper{db: db, clerk: clerk, kv: redisSyncKV{rdb}, on: enabled, log: log}
}

// Run deletes unused accounts, at most UnusedAccountsPerRun, on one replica at
// a time. A nil sweeper does nothing.
func (s *AccountSweeper) Run(parent context.Context) {
	if s == nil || !s.on {
		return
	}
	ok, err := s.kv.setNX(parent, redisx.KeyListenAccountSweepLock, unusedLockTTL)
	if err != nil {
		s.log.WarnContext(parent, "unused accounts: no lock, nothing deleted", logging.Err(err))
		return
	}
	if !ok {
		return // another replica
	}
	// The lock outlives the run (the TTL is longer than its timeout).
	defer func() { _ = s.kv.del(context.WithoutCancel(parent), redisx.KeyListenAccountSweepLock) }()
	ctx, cancel := context.WithTimeout(parent, unusedRunTimeout)
	defer cancel()
	if err := s.db.MarkLinkAccounts(ctx); err != nil {
		s.log.WarnContext(ctx, "unused accounts: marking failed, nothing deleted", logging.Err(err))
		return
	}
	ids, err := s.db.RipeLinkAccounts(ctx, UnusedAccountWait, unusedCandidates)
	if err != nil {
		s.log.WarnContext(ctx, "unused accounts: listing failed, nothing deleted", logging.Err(err))
		return
	}
	deletions, failed := 0, 0
	for _, id := range ids {
		if deletions >= UnusedAccountsPerRun || failed >= unusedMaxErrors || ctx.Err() != nil {
			break
		}
		tried, err := s.step(ctx, id)
		if tried {
			deletions++
		}
		if err != nil {
			failed++
			s.log.WarnContext(ctx, "unused account left for the next run", slog.String("clerk_user_id", id), logging.Err(err))
			continue
		}
		failed = 0
	}
}

// step decides about one account; tried reports that a deletion was sent.
func (s *AccountSweeper) step(parent context.Context, id string) (tried bool, err error) {
	ctx, cancel := context.WithTimeout(parent, unusedStepTimeout)
	defer cancel()
	deleted := ""
	err = s.db.DecideLinkAccount(ctx, id, UnusedAccountWait, func(ctx context.Context, a store.LinkAccount) (store.LinkAccountVerdict, error) {
		keep, gone, err := s.clerk.InspectUnused(ctx, a)
		switch {
		case err != nil:
			return store.LinkAccountVerdict{}, err
		case gone:
			return store.LinkAccountVerdict{Gone: true}, nil
		case keep != "":
			s.log.InfoContext(ctx, "account of an invite link claim kept", slog.String("clerk_user_id", id), slog.String("reason", keep))
			return store.LinkAccountVerdict{Kept: keep}, nil
		}
		tried = true
		gone, err = s.clerk.DeleteUnused(ctx, id)
		if err != nil {
			return store.LinkAccountVerdict{}, err
		}
		if !gone {
			deleted = a.Email
		}
		return store.LinkAccountVerdict{Gone: true}, nil
	})
	if deleted != "" {
		// Audited even when storing the verdict failed (the next run then finds
		// the account gone).
		actx, cancel := context.WithTimeout(context.WithoutCancel(parent), unusedStepTimeout)
		defer cancel()
		detail := map[string]any{"clerk_user_id": id, "email": deleted}
		if aerr := s.db.Audit(actx, "system", "listener.unused_account_deleted", detail, ""); aerr != nil {
			s.log.ErrorContext(ctx, "audit write failed for a deleted account", slog.String("clerk_user_id", id), logging.Err(aerr))
		}
	}
	return tried, err
}
