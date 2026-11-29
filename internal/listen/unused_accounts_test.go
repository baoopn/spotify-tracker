package listen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/baoopn/spotify-tracker/internal/platform/redisx"
	"github.com/baoopn/spotify-tracker/internal/store"
)

type fakeAccountStore struct {
	ripe      []string
	gone      map[string]bool // no candidate any more when decided
	verdicts  map[string]store.LinkAccountVerdict
	markErr   error
	listErr   error
	commitErr error
	marks     int
	audits    []string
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

func (f *fakeAccountStore) DecideLinkAccount(ctx context.Context, id string, wait time.Duration,
	decide func(ctx context.Context, a store.LinkAccount) (store.LinkAccountVerdict, error)) error {
	if _, ok := ctx.Deadline(); !ok || wait != time.Hour {
		return errors.New("no deadline, or a short wait")
	}
	if f.gone[id] {
		return nil
	}
	v, err := decide(ctx, store.LinkAccount{ClerkUserID: id, Email: id + "@example.com"})
	if err != nil {
		return err
	}
	if f.commitErr == nil {
		f.verdicts[id] = v
	}
	return f.commitErr
}

func (f *fakeAccountStore) Audit(_ context.Context, actor, action string, detail any, _ string) error {
	raw, _ := json.Marshal(detail)
	f.audits = append(f.audits, actor+" "+action+" "+string(raw))
	return nil
}

type fakeAccounts struct {
	keep       map[string]string
	missing    map[string]bool
	inspectErr error
	deleteErr  error
	deleteGone bool
	inspected  []string
	deleted    []string
}

func (f *fakeAccounts) InspectUnused(_ context.Context, a store.LinkAccount) (string, bool, error) {
	f.inspected = append(f.inspected, a.ClerkUserID)
	return f.keep[a.ClerkUserID], f.missing[a.ClerkUserID], f.inspectErr
}

func (f *fakeAccounts) DeleteUnused(_ context.Context, id string) (bool, error) {
	f.deleted = append(f.deleted, id)
	return f.deleteGone, f.deleteErr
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
	h := &sweepHarness{db: &fakeAccountStore{ripe: ids, verdicts: map[string]store.LinkAccountVerdict{}, gone: map[string]bool{}},
		cl: &fakeAccounts{}, kv: &sweepKV{}, logs: &bytes.Buffer{}}
	h.s = &AccountSweeper{db: h.db, clerk: h.cl, kv: h.kv, on: true, log: slog.New(slog.NewTextHandler(h.logs, nil))}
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
	if len(h.db.audits) != 1 || h.db.audits[0] != `system listener.unused_account_deleted {"clerk_user_id":"a","email":"a@example.com"}` {
		t.Errorf("audits = %v", h.db.audits)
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

// Off, or any doubt about the lock or the database: nothing is asked or
// deleted.
func TestSweepFailsClosed(t *testing.T) {
	for name, mut := range map[string]func(*sweepHarness){
		"kill switch":   func(h *sweepHarness) { h.s.on = false },
		"other replica": func(h *sweepHarness) { h.kv.taken = true },
		"redis down":    func(h *sweepHarness) { h.kv.err = errors.New("down") },
		"mark fails":    func(h *sweepHarness) { h.db.markErr = errors.New("db") },
		"list fails":    func(h *sweepHarness) { h.db.listErr = errors.New("db") },
	} {
		h := newSweep("a")
		mut(h)
		h.s.Run(context.Background())
		if len(h.cl.inspected)+len(h.cl.deleted)+len(h.db.audits) != 0 {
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

// Errors leave the account for the next run, and an outage stops the run.
func TestSweepErrors(t *testing.T) {
	h := newSweep("a", "b", "c", "d", "e")
	h.cl.inspectErr = errors.New("clerk: 500")
	h.s.Run(context.Background())
	if len(h.cl.inspected) != unusedMaxErrors || len(h.cl.deleted) != 0 || len(h.db.verdicts) != 0 || len(h.db.audits) != 0 {
		t.Errorf("read errors: %+v %v", h.cl, h.db.verdicts)
	}
	h = newSweep("a")
	h.cl.deleteErr = errors.New("clerk: 500")
	h.s.Run(context.Background())
	if len(h.db.verdicts) != 0 || len(h.db.audits) != 0 {
		t.Errorf("delete error: %v %v", h.db.verdicts, h.db.audits)
	}
	// Already gone: done, and not our deletion.
	h = newSweep("a")
	h.cl.deleteGone = true
	h.s.Run(context.Background())
	if !h.db.verdicts["a"].Gone || len(h.db.audits) != 0 {
		t.Errorf("gone: %v %v", h.db.verdicts, h.db.audits)
	}
	// Deleted but not stored: still audited.
	h = newSweep("a")
	h.db.commitErr = errors.New("commit")
	h.s.Run(context.Background())
	if len(h.db.audits) != 1 {
		t.Errorf("commit error: %v", h.db.audits)
	}
}
