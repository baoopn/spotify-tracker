package listen

import (
	"context"
	"errors"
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
	// Clerk is asked while the lock that claims take is held, so one account
	// may take 5 s: reading it, then deleting it.
	unusedReadTimeout   = 3 * time.Second
	unusedDeleteTimeout = 2 * time.Second
	// unusedTxTimeout also has room for waiting for the lock and for storing
	// the outcome.
	unusedTxTimeout  = 8 * time.Second
	unusedRunTimeout = 12 * time.Minute
	unusedLockTTL    = 15 * time.Minute
	// unusedSettle is how long a delete call with an unknown outcome is left
	// before the account is read again.
	unusedSettle = time.Minute
)

// ErrDeleteRefused means Clerk answered that it did not delete an account.
var ErrDeleteRefused = errors.New("clerk refused to delete the account")

// accountDirectory reads and deletes Clerk accounts (implemented by
// *admin.LinkDirectory).
type accountDirectory interface {
	// InspectUnused reads the account now. keep is why it must stay ("" when
	// every condition for deleting it holds), gone means Clerk no longer has
	// it. An error means Clerk could not be read: nothing is decided.
	InspectUnused(ctx context.Context, a store.LinkAccount) (keep string, gone bool, err error)
	// DeleteUnused deletes the account (also when Clerk had it no longer).
	// ErrDeleteRefused means Clerk definitely did not delete it; after any
	// other error it may be gone.
	DeleteUnused(ctx context.Context, clerkUserID string) error
}

// accountStore keeps the records of created accounts (implemented by
// *store.Store).
type accountStore interface {
	MarkLinkAccounts(ctx context.Context) error
	RipeLinkAccounts(ctx context.Context, wait time.Duration, limit int) ([]string, error)
	DecideLinkAccount(ctx context.Context, clerkUserID string, wait time.Duration,
		decide func(a store.LinkAccount, intent store.DeleteIntent) (store.LinkAccountVerdict, error)) error
	TouchLinkAccount(ctx context.Context, clerkUserID string) error
	UnresolvedLinkDeletes(ctx context.Context, age time.Duration, limit int) ([]string, error)
	ResolveLinkDelete(ctx context.Context, clerkUserID string,
		inspect func(a store.LinkAccount) (store.LinkAccountVerdict, error)) error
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
	// settle is unusedSettle (tests shorten it).
	settle time.Duration
}

// NewAccountSweeper builds a sweeper. enabled is
// LISTEN_DELETE_UNUSED_ACCOUNTS: when false (the default) nothing is read,
// marked or deleted.
func NewAccountSweeper(db accountStore, rdb *redis.Client, clerk accountDirectory, enabled bool, log *slog.Logger) *AccountSweeper {
	return &AccountSweeper{db: db, clerk: clerk, kv: redisSyncKV{rdb}, on: enabled, log: log, settle: unusedSettle}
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
	// Deletes a run before left unresolved come first.
	if !s.resolve(ctx) {
		return
	}
	if err := s.db.MarkLinkAccounts(ctx); err != nil {
		s.log.WarnContext(ctx, "unused accounts: marking failed, nothing deleted", logging.Err(err))
		return
	}
	ids, err := s.db.RipeLinkAccounts(ctx, UnusedAccountWait, unusedCandidates)
	if err != nil {
		s.log.WarnContext(ctx, "unused accounts: listing failed, nothing deleted", logging.Err(err))
		return
	}
	deletions, failed, unresolved := 0, 0, false
	for _, id := range ids {
		if deletions >= UnusedAccountsPerRun || failed >= unusedMaxErrors || ctx.Err() != nil {
			break
		}
		tried, open, err := s.step(ctx, id)
		if tried {
			deletions++
		}
		unresolved = unresolved || open
		if err != nil {
			failed++
			s.failed(ctx, id, err)
			continue
		}
		failed = 0
	}
	if unresolved {
		// Not left until tomorrow: the account counts as gone until then.
		select {
		case <-ctx.Done():
		case <-time.After(s.settle):
			s.resolve(ctx)
		}
	}
}

// failed logs a failed attempt and moves the account behind the others.
func (s *AccountSweeper) failed(ctx context.Context, id string, err error) {
	s.log.WarnContext(ctx, "unused account left for later", slog.String("clerk_user_id", id), logging.Err(err))
	tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), unusedDeleteTimeout)
	defer cancel()
	if err := s.db.TouchLinkAccount(tctx, id); err != nil {
		s.log.WarnContext(ctx, "noting the attempt failed", logging.Err(err))
	}
}

// resolve settles deletes whose outcome is unknown. False means the database
// could not be asked, or Clerk is out.
func (s *AccountSweeper) resolve(ctx context.Context) bool {
	ids, err := s.db.UnresolvedLinkDeletes(ctx, s.settle, unusedCandidates)
	if err != nil {
		s.log.WarnContext(ctx, "unused accounts: listing unresolved deletes failed, nothing deleted", logging.Err(err))
		return false
	}
	failed := 0
	for _, id := range ids {
		if failed >= unusedMaxErrors || ctx.Err() != nil {
			return false
		}
		tctx, cancel := context.WithTimeout(ctx, unusedTxTimeout)
		err := s.db.ResolveLinkDelete(tctx, id, func(a store.LinkAccount) (store.LinkAccountVerdict, error) { return s.inspect(tctx, a) })
		cancel()
		if err != nil {
			failed++
			s.failed(ctx, id, err)
			continue
		}
		failed = 0
	}
	return true
}

// inspect reads an account; the zero verdict means it may be deleted.
func (s *AccountSweeper) inspect(parent context.Context, a store.LinkAccount) (store.LinkAccountVerdict, error) {
	ctx, cancel := context.WithTimeout(parent, unusedReadTimeout)
	defer cancel()
	keep, gone, err := s.clerk.InspectUnused(ctx, a)
	if err != nil {
		return store.LinkAccountVerdict{}, err
	}
	if keep != "" && !gone {
		s.log.InfoContext(ctx, "account of an invite link claim kept", slog.String("clerk_user_id", a.ClerkUserID), slog.String("reason", keep))
	}
	return store.LinkAccountVerdict{Gone: gone, Kept: keep}, nil
}

// step decides about one account. tried reports that its deletion was
// started, unresolved that the outcome is unknown. Once started, it is
// finished and recorded whatever happens to parent (a shutdown).
func (s *AccountSweeper) step(parent context.Context, id string) (tried, unresolved bool, err error) {
	tctx, cancel := context.WithTimeout(context.WithoutCancel(parent), unusedTxTimeout)
	defer cancel()
	var refused error
	err = s.db.DecideLinkAccount(tctx, id, UnusedAccountWait, func(a store.LinkAccount, intent store.DeleteIntent) (store.LinkAccountVerdict, error) {
		v, err := s.inspect(parent, a)
		if err != nil || v != (store.LinkAccountVerdict{}) {
			return v, err
		}
		// From the first attempt to write it, the intent may be committed.
		tried, unresolved = true, true
		if err := intent(tctx); err != nil {
			return v, err
		}
		dctx, cancel := context.WithTimeout(context.WithoutCancel(parent), unusedDeleteTimeout)
		defer cancel()
		err = s.clerk.DeleteUnused(dctx, id)
		if errors.Is(err, ErrDeleteRefused) {
			refused = err
			return store.LinkAccountVerdict{}, nil // not deleted: the intent is over
		}
		return store.LinkAccountVerdict{Gone: err == nil}, err
	})
	if err != nil {
		return tried, unresolved, err
	}
	return tried, false, refused
}
