package listen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/caarlos0/env/v11"

	"github.com/baoopn/spotify-tracker/internal/config"
	"github.com/baoopn/spotify-tracker/internal/platform/redisx"
	"github.com/baoopn/spotify-tracker/internal/store"
)

type fakeAccountStore struct {
	ripe       []string
	gone       map[string]bool // no candidate any more when decided
	verdicts   map[string]store.LinkAccountVerdict
	markErr    error
	listErr    error
	commitErr  error
	marks      int
	intents    map[string]bool
	intentErr  error
	resolveErr error
	touched    []string
	calls      []string
	ctxs       []context.Context
}

func (f *fakeAccountStore) MarkLinkAccounts(context.Context) error {
	f.marks++
	return f.markErr
}

func (f *fakeAccountStore) RipeLinkAccounts(_ context.Context, wait time.Duration, limit int) ([]string, error) {
	if wait != time.Hour || limit != unusedCandidates {
		return nil, fmt.Errorf("wait %s, limit %d", wait, limit)
	}
	return f.ripe, f.listErr
}

// DecideLinkAccount keeps the store's rules: an intent stays unless the
// verdict is stored.
func (f *fakeAccountStore) DecideLinkAccount(ctx context.Context, id string, wait time.Duration,
	decide func(a store.LinkAccount, intent store.DeleteIntent) (store.LinkAccountVerdict, error)) error {
	if _, ok := ctx.Deadline(); !ok || wait != time.Hour {
		return errors.New("no deadline, or a short wait")
	}
	f.ctxs = append(f.ctxs, ctx)
	if f.gone[id] {
		return nil
	}
	v, err := decide(store.LinkAccount{ClerkUserID: id, Email: id + "@example.com"}, func(context.Context) error {
		if f.intentErr != nil {
			return f.intentErr
		}
		f.calls = append(f.calls, "intent "+id)
		f.intents[id] = true
		return nil
	})
	if err != nil {
		return err
	}
	if f.commitErr != nil {
		return f.commitErr
	}
	f.verdicts[id] = v
	delete(f.intents, id)
	return nil
}

func (f *fakeAccountStore) TouchLinkAccount(_ context.Context, id string) error {
	f.touched = append(f.touched, id)
	return nil
}

func (f *fakeAccountStore) UnresolvedLinkDeletes(context.Context, time.Duration, int) ([]string, error) {
	var ids []string
	for id := range f.intents {
		ids = append(ids, id)
	}
	return ids, f.resolveErr
}

func (f *fakeAccountStore) ResolveLinkDelete(_ context.Context, id string,
	inspect func(a store.LinkAccount) (store.LinkAccountVerdict, error)) error {
	f.calls = append(f.calls, "resolve "+id)
	v, err := inspect(store.LinkAccount{ClerkUserID: id})
	if err != nil {
		return err
	}
	f.verdicts[id] = v
	delete(f.intents, id)
	return nil
}

type fakeAccounts struct {
	keep       map[string]string
	missing    map[string]bool
	inspectErr error
	deleteErr  error
	onDelete   func(ctx context.Context)
	inspected  []string
	deleted    []string
}

func (f *fakeAccounts) InspectUnused(_ context.Context, a store.LinkAccount) (string, bool, error) {
	f.inspected = append(f.inspected, a.ClerkUserID)
	return f.keep[a.ClerkUserID], f.missing[a.ClerkUserID], f.inspectErr
}

func (f *fakeAccounts) DeleteUnused(ctx context.Context, id string) error {
	f.deleted = append(f.deleted, id)
	if f.onDelete != nil {
		f.onDelete(ctx)
	}
	return f.deleteErr
}

type sweepHarness struct {
	s    *AccountSweeper
	db   *fakeAccountStore
	cl   *fakeAccounts
	kv   *sweepKV
	logs *bytes.Buffer
}

// sweepKV is the sweep's Redis lock.
type sweepKV struct {
	taken bool
	err   error
	ttl   time.Duration
}

func (k *sweepKV) setNX(_ context.Context, key string, ttl time.Duration) (bool, error) {
	if k.err != nil || k.taken || key != redisx.KeyListenAccountSweepLock {
		return false, k.err
	}
	k.taken, k.ttl = true, ttl
	return true, nil
}
func (k *sweepKV) get(context.Context, string) ([]byte, error) { return nil, errors.New("unused") }
func (k *sweepKV) set(context.Context, string, []byte) error   { return errors.New("unused") }
func (k *sweepKV) del(context.Context, ...string) error {
	k.taken = false
	return nil
}

func newSweep(ids ...string) *sweepHarness {
	h := &sweepHarness{db: &fakeAccountStore{ripe: ids, verdicts: map[string]store.LinkAccountVerdict{}, gone: map[string]bool{},
		intents: map[string]bool{}},
		cl: &fakeAccounts{}, kv: &sweepKV{}, logs: &bytes.Buffer{}}
	h.s = &AccountSweeper{db: h.db, clerk: h.cl, kv: h.kv, on: true, settle: time.Millisecond, log: slog.New(slog.NewTextHandler(h.logs, nil))}
	return h
}

func TestSweepDeletesKeepsAndSkips(t *testing.T) {
	h := newSweep("a", "b", "c", "d")
	h.cl.keep = map[string]string{"b": "last_sign_in_at"}
	h.cl.missing = map[string]bool{"c": true}
	h.db.gone["d"] = true // claimed or invited again meanwhile
	h.s.Run(context.Background())
	if strings.Join(h.cl.deleted, ",") != "a" || strings.Join(h.cl.inspected, ",") != "a,b,c" {
		t.Errorf("deleted %v, inspected %v", h.cl.deleted, h.cl.inspected)
	}
	want := map[string]store.LinkAccountVerdict{"a": {Gone: true}, "b": {Kept: "last_sign_in_at"}, "c": {Gone: true}}
	if fmt.Sprint(h.db.verdicts) != fmt.Sprint(want) {
		t.Errorf("verdicts = %v", h.db.verdicts)
	}
	if strings.Join(h.db.calls, ",") != "intent a" {
		t.Errorf("calls = %v (only a is deleted)", h.db.calls)
	}
	if h.kv.taken || h.kv.ttl <= unusedRunTimeout {
		t.Errorf("lock kept, or shorter than a run: %s", h.kv.ttl)
	}
}

func TestSweepCap(t *testing.T) {
	var ids []string
	for i := range 45 {
		ids = append(ids, fmt.Sprint("u", i))
	}
	h := newSweep(ids...)
	h.s.Run(context.Background())
	if len(h.cl.deleted) != UnusedAccountsPerRun || UnusedAccountsPerRun != 20 {
		t.Errorf("deleted %d", len(h.cl.deleted))
	}
}

// With the default settings nothing is deleted: no DELETE, no intent, not even
// a look at Clerk, also with deletes an earlier run left open. Claims still
// record the accounts they make. Turned on, the same setup deletes.
func TestSweepIsOffByDefault(t *testing.T) {
	t.Setenv("LISTEN_DELETE_UNUSED_ACCOUNTS", "")
	var cfg config.Listen
	if err := env.Parse(&cfg); err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{cfg.DeleteUnusedAccounts, true} {
		h := newSweep("a")
		h.db.intents["left"] = true
		s := NewAccountSweeper(h.db, nil, h.cl, on, h.s.log)
		s.kv, s.settle = h.kv, time.Millisecond
		s.Run(context.Background())
		if on {
			if strings.Join(h.cl.deleted, ",") != "a" || strings.Join(h.db.calls, ",") != "resolve left,intent a" {
				t.Errorf("on: deleted %v, calls %v", h.cl.deleted, h.db.calls)
			}
			continue
		}
		if len(h.cl.deleted)+len(h.cl.inspected)+len(h.db.calls)+len(h.db.verdicts)+len(h.db.touched)+h.db.marks != 0 || h.kv.ttl != 0 {
			t.Errorf("off: deleted %v, inspected %v, calls %v", h.cl.deleted, h.cl.inspected, h.db.calls)
		}
	}
	if cfg.DeleteUnusedAccounts {
		t.Error("deleting is on by default")
	}
	c := newTestLinks(t)
	if err := c.l.Claim(context.Background(), c.in); err != nil || len(c.db.recorded) != 1 {
		t.Errorf("claim = %v, recorded %v", err, c.db.recorded)
	}
}

// Off, or any doubt about the lock or the database: nothing is asked or
// deleted.
func TestSweepFailsClosed(t *testing.T) {
	for name, mut := range map[string]func(*sweepHarness){
		"kill switch":   func(h *sweepHarness) { h.s.on = false },
		"other replica": func(h *sweepHarness) { h.kv.taken = true },
		"redis down":    func(h *sweepHarness) { h.kv.err = errors.New("down") },
		"mark fails":    func(h *sweepHarness) { h.db.markErr = errors.New("db") },
		"list fails":    func(h *sweepHarness) { h.db.listErr = errors.New("db") },
		"resolve fails": func(h *sweepHarness) { h.db.resolveErr = errors.New("db") },
	} {
		h := newSweep("a")
		mut(h)
		h.s.Run(context.Background())
		if len(h.cl.inspected)+len(h.cl.deleted) != 0 {
			t.Errorf("%s: inspected %v deleted %v", name, h.cl.inspected, h.cl.deleted)
		}
	}
	h := newSweep("a")
	h.s.on = false
	h.s.Run(context.Background())
	if h.db.marks != 0 {
		t.Error("the kill switch still marked accounts")
	}
	var none *AccountSweeper
	none.Run(context.Background()) // listen along or Clerk is off
}

// Errors leave the account for later, and an outage stops the run.
func TestSweepErrors(t *testing.T) {
	h := newSweep("a", "b", "c", "d", "e")
	h.cl.inspectErr = errors.New("clerk: 500")
	h.s.Run(context.Background())
	if len(h.cl.inspected) != unusedMaxErrors || len(h.cl.deleted) != 0 || len(h.db.verdicts) != 0 || strings.Join(h.db.touched, ",") != "a,b,c" {
		t.Errorf("read errors: %+v %v %v", h.cl, h.db.verdicts, h.db.touched)
	}
	// The intent could not be stored: nothing is deleted.
	h = newSweep("a")
	h.db.intentErr = errors.New("db")
	h.s.Run(context.Background())
	if len(h.cl.deleted) != 0 || len(h.db.verdicts) != 0 {
		t.Errorf("intent error: %v %v", h.cl.deleted, h.db.verdicts)
	}
	// Clerk says no: the intent is over, and the account stays a candidate.
	h = newSweep("a", "b")
	h.cl.deleteErr = fmt.Errorf("%w: 403", ErrDeleteRefused)
	h.s.Run(context.Background())
	if len(h.db.intents) != 0 || h.db.verdicts["a"] != (store.LinkAccountVerdict{}) || len(h.cl.deleted) != 2 || len(h.db.touched) != 2 {
		t.Errorf("refused: %+v %v", h.db, h.cl.deleted)
	}
}

// A delete whose outcome is unknown is read again soon, and first of all in
// the next run.
func TestSweepAmbiguousDelete(t *testing.T) {
	h := newSweep("a")
	h.cl.deleteErr = context.DeadlineExceeded
	h.cl.onDelete = func(context.Context) { h.cl.missing = map[string]bool{"a": true} } // it did happen
	h.s.Run(context.Background())
	if !h.db.verdicts["a"].Gone || len(h.db.intents) != 0 || strings.Join(h.db.calls, ",") != "intent a,resolve a" {
		t.Errorf("deleted: %v %v", h.db.verdicts, h.db.calls)
	}
	// It did not, and someone uses it by now.
	h = newSweep("a")
	h.cl.deleteErr = errors.New("clerk: 502")
	h.cl.onDelete = func(context.Context) { h.cl.keep = map[string]string{"a": "last_sign_in_at"} }
	h.s.Run(context.Background())
	if h.db.verdicts["a"].Kept != "last_sign_in_at" {
		t.Errorf("in use: %v", h.db.verdicts)
	}
	// Committing the outcome failed: the same.
	h = newSweep("a")
	h.db.commitErr = errors.New("commit")
	h.cl.onDelete = func(context.Context) { h.cl.missing = map[string]bool{"a": true} }
	h.s.Run(context.Background())
	if !h.db.verdicts["a"].Gone {
		t.Errorf("commit error: %v", h.db.verdicts)
	}
	// Left by a run before: resolved before anything is deleted.
	h = newSweep("b")
	h.db.intents["a"] = true
	h.cl.missing = map[string]bool{"a": true}
	h.s.Run(context.Background())
	if got := strings.Join(h.db.calls, ","); got != "resolve a,intent b" {
		t.Errorf("order = %s", got)
	}
	// Clerk is out: nothing else is tried.
	h = newSweep("b")
	for _, id := range []string{"x", "y", "z", "w"} {
		h.db.intents[id] = true
	}
	h.cl.inspectErr = errors.New("clerk: 500")
	h.s.Run(context.Background())
	if len(h.cl.deleted) != 0 || h.db.marks != 0 || len(h.db.intents) != 4 {
		t.Errorf("outage: %v, marks %d", h.cl.deleted, h.db.marks)
	}
}

// A shutdown in the middle of a deletion neither cancels it nor loses its
// outcome, and no new one starts.
func TestSweepShutdown(t *testing.T) {
	h := newSweep("a", "b")
	ctx, cancel := context.WithCancel(context.Background())
	h.cl.onDelete = func(dctx context.Context) {
		cancel()
		if dl, ok := dctx.Deadline(); dctx.Err() != nil || !ok || time.Until(dl) > unusedDeleteTimeout {
			t.Errorf("the delete call was cancelled or has no deadline: %v", dctx.Err())
		}
		if h.db.ctxs[0].Err() != nil {
			t.Error("storing the outcome was cancelled")
		}
	}
	h.s.Run(ctx)
	if !h.db.verdicts["a"].Gone || strings.Join(h.cl.deleted, ",") != "a" {
		t.Errorf("verdicts %v, deleted %v", h.db.verdicts, h.cl.deleted)
	}
	// Before it: nothing starts.
	h = newSweep("a")
	h.s.Run(ctx)
	if len(h.cl.deleted) != 0 {
		t.Errorf("deleted after the shutdown: %v", h.cl.deleted)
	}
	if unusedReadTimeout+unusedDeleteTimeout > 5*time.Second {
		t.Error("one account may hold the lock for more than 5 s")
	}
}
