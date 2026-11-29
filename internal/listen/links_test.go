package listen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/baoopn/spotify-tracker/internal/store"
)

type fakeLinkStore struct {
	calls      []string // in order, with the directory's
	claimable  error
	check      error
	claim      error
	result     store.ClaimedLink
	got        store.LinkClaim
	audits     []string
	recorded   []store.LinkAccount
	recordHash []byte
	recordErr  error
	goneOnce   bool // the first claim answers ErrAccountGone
}

func (f *fakeLinkStore) LinkClaimable(_ context.Context, _ []byte, _ string, maxClaims int) error {
	f.calls = append(f.calls, "claimable")
	if maxClaims != LinkMaxClaims {
		return errors.New("wrong limit")
	}
	return f.claimable
}

func (f *fakeLinkStore) RecordLinkAccount(_ context.Context, hash []byte, a store.LinkAccount) error {
	f.recorded = append(f.recorded, a)
	f.recordHash = hash
	return f.recordErr
}

func (f *fakeLinkStore) CheckListenerClaim(_ context.Context, c store.LinkClaim, _ int) error {
	f.calls = append(f.calls, "check")
	if c.Refuse {
		return store.ErrLinkEmail
	}
	return f.check
}

func (f *fakeLinkStore) ClaimListenerLink(_ context.Context, c store.LinkClaim, _ int) (store.ClaimedLink, error) {
	f.calls = append(f.calls, "claim")
	if f.goneOnce {
		f.goneOnce = false
		return store.ClaimedLink{}, store.ErrAccountGone
	}
	f.got = c
	if c.Refuse {
		return store.ClaimedLink{}, store.ErrLinkEmail
	}
	return f.result, f.claim
}

func (f *fakeLinkStore) Audit(ctx context.Context, actor, action string, detail any, ip string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	raw, _ := json.Marshal(detail)
	f.audits = append(f.audits, actor+" "+action+" "+string(raw)+ip)
	return nil
}

type fakeDirectory struct {
	db        *fakeLinkStore
	acc       LinkAccounts
	again     *LinkAccounts // answer of the second lookup
	lookups   int
	lookupErr error
	createErr error
	onCreate  func()
	revokeErr error
}

func (d *fakeDirectory) Lookup(context.Context, string) (LinkAccounts, error) {
	d.db.calls = append(d.db.calls, "lookup")
	if d.lookups++; d.lookups > 1 && d.again != nil {
		return *d.again, d.lookupErr
	}
	return d.acc, d.lookupErr
}

func (d *fakeDirectory) Create(_ context.Context, email string) (store.LinkAccount, error) {
	d.db.calls = append(d.db.calls, "create "+email)
	if d.onCreate != nil {
		d.onCreate()
	}
	if d.createErr != nil {
		return store.LinkAccount{}, d.createErr
	}
	return store.LinkAccount{ClerkUserID: "user_new", Email: email, AccountCreatedAt: time.Unix(1, 0)}, nil
}

func (d *fakeDirectory) RevokeInvitation(_ context.Context, id string) error {
	d.db.calls = append(d.db.calls, "revoke "+id)
	return d.revokeErr
}

type linksHarness struct {
	l    *Links
	db   *fakeLinkStore
	dir  *fakeDirectory
	rate *memRate
	in   ClaimInput
	logs *bytes.Buffer
}

func newTestLinks(t *testing.T) *linksHarness {
	t.Helper()
	db := &fakeLinkStore{result: store.ClaimedLink{LinkID: 3, ListenerID: 9}}
	h := &linksHarness{db: db, dir: &fakeDirectory{db: db}, rate: &memRate{m: map[string]int64{}}, logs: &bytes.Buffer{}}
	now := time.Date(2026, 11, 28, 12, 40, 0, 0, time.UTC)
	h.l = &Links{db: db, clerk: h.dir, log: slog.New(slog.NewTextHandler(h.logs, nil)),
		gate: gate{rate: h.rate, now: func() time.Time { return now }}}
	token, hash, err := NewLinkToken()
	if err != nil || len(token) != 43 || len(hash) != 32 {
		t.Fatalf("token length %d, hash %d, %v", len(token), len(hash), err)
	}
	h.in = ClaimInput{Token: token, Email: "ann@example.com", ClientHash: "h"}
	return h
}

func TestClaimNewAccount(t *testing.T) {
	h := newTestLinks(t)
	ctx := context.Background()
	old := "inv_1"
	h.db.result.OldInvitationID = &old
	h.dir.revokeErr = errors.New("clerk down") // only logged
	if err := h.l.Claim(ctx, h.in); err != nil {
		t.Fatal(err)
	}
	// The link is checked before the email is looked up, and nothing is
	// created before the claim is known to be possible.
	if got := strings.Join(h.db.calls, ","); got != "claimable,lookup,check,create ann@example.com,claim,revoke inv_1" {
		t.Errorf("calls = %s", got)
	}
	if !bytes.Equal(h.db.got.TokenHash, hashToken(h.in.Token)) {
		t.Error("not looked up by hash")
	}
	if len(h.db.audits) != 1 || h.db.audits[0] != `ann@example.com listener.link_claimed {"id":3,"listener_id":9}` {
		t.Errorf("audits = %v", h.db.audits)
	}
	// A repeat of the same email is not audited again.
	h.db.result.Again, h.dir.acc.Owned = true, true
	if err := h.l.Claim(ctx, h.in); err != nil || len(h.db.audits) != 1 {
		t.Errorf("repeat = %v, audits %d", err, len(h.db.audits))
	}
	for k := range h.rate.m {
		if !strings.HasPrefix(k, "spotify-tracker:listen:claims:rate:h:") {
			t.Errorf("rate key = %q", k)
		}
	}
	if strings.Contains(h.logs.String(), h.in.Token) || strings.Contains(strings.Join(h.db.audits, ""), h.in.Token) {
		t.Error("the token was logged or audited")
	}
}

func TestClaimRefusals(t *testing.T) {
	boom := errors.New("boom")
	for _, c := range []struct {
		name  string
		mut   func(*linksHarness)
		want  error
		calls string
	}{
		{"bad token", func(h *linksHarness) { h.in.Token = "nope" }, ErrLinkInvalid, ""},
		{"long token", func(h *linksHarness) { h.in.Token = strings.Repeat("a", 5000) }, ErrLinkInvalid, ""},
		{"ended link", func(h *linksHarness) { h.db.claimable = ErrLinkInvalid }, ErrLinkInvalid, "claimable"},
		{"clerk down", func(h *linksHarness) { h.dir.lookupErr = ErrAccountsUnavailable }, ErrAccountsUnavailable, "claimable,lookup"},
		{"admin or banned", func(h *linksHarness) { h.dir.acc.Refuse = true }, ErrEmailNotUsable, "claimable,lookup,check"},
		{"revoked or taken", func(h *linksHarness) { h.db.check = ErrEmailNotUsable }, ErrEmailNotUsable, "claimable,lookup,check"},
		{"ended meanwhile", func(h *linksHarness) { h.db.claim = ErrLinkInvalid }, ErrLinkInvalid, "claimable,lookup,check,create ann@example.com,claim"},
		{"database", func(h *linksHarness) { h.db.check = boom }, boom, "claimable,lookup,check"},
		// A failed create stores no claim.
		{"create fails", func(h *linksHarness) { h.dir.createErr = ErrAccountsUnavailable }, ErrAccountsUnavailable, "claimable,lookup,check,create ann@example.com"},
		// An address Clerk refuses counts as a refused attempt.
		{"address refused", func(h *linksHarness) { h.dir.createErr = ErrEmailNotUsable }, ErrEmailNotUsable, "claimable,lookup,check,create ann@example.com,claim"},
		// Only an unverified match: nobody could sign in with the email.
		{"unverified on another account", func(h *linksHarness) {
			h.dir.acc = LinkAccounts{UserIDs: []string{"user_x"}, Emails: []string{"ann@example.com"}}
			h.dir.createErr = ErrAccountExists
		}, ErrEmailNotUsable, "claimable,lookup,check,create ann@example.com,lookup,claim"},
		{"an admin appeared meanwhile", func(h *linksHarness) {
			h.dir.createErr, h.dir.again = ErrAccountExists, &LinkAccounts{Owned: true, Refuse: true}
		}, ErrEmailNotUsable, "claimable,lookup,check,create ann@example.com,lookup,claim"},
		{"turnstile", func(h *linksHarness) { h.l.WithTurnstile(&fakeVerifier{err: ErrTurnstileFailed}) }, ErrTurnstileFailed, ""},
	} {
		h := newTestLinks(t)
		c.mut(h)
		err := h.l.Claim(context.Background(), h.in)
		if !errors.Is(err, c.want) || strings.Join(h.db.calls, ",") != c.calls || len(h.db.audits) != 0 {
			t.Errorf("%s = %v, calls %v, audits %v", c.name, err, h.db.calls, h.db.audits)
		}
	}
}

// Only an account our own call made is recorded.
func TestClaimRecordsCreatedAccount(t *testing.T) {
	ctx := context.Background()
	h := newTestLinks(t)
	if err := h.l.Claim(ctx, h.in); err != nil || len(h.db.recorded) != 1 || h.db.recorded[0].ClerkUserID != "user_new" ||
		h.db.recorded[0].Email != "ann@example.com" || !bytes.Equal(h.db.recordHash, hashToken(h.in.Token)) {
		t.Errorf("recorded = %+v %v", h.db.recorded, err)
	}
	for name, mut := range map[string]func(*linksHarness){
		"owned":       func(h *linksHarness) { h.dir.acc.Owned = true },
		"exists":      func(h *linksHarness) { h.dir.createErr, h.dir.again = ErrAccountExists, &LinkAccounts{Owned: true} },
		"refused":     func(h *linksHarness) { h.dir.createErr = ErrEmailNotUsable },
		"clerk error": func(h *linksHarness) { h.dir.createErr = ErrAccountsUnavailable },
	} {
		h := newTestLinks(t)
		mut(h)
		_ = h.l.Claim(ctx, h.in)
		if len(h.db.recorded) != 0 {
			t.Errorf("%s: recorded %+v", name, h.db.recorded)
		}
	}
	// Not recorded: the claim stands, and the log names the account.
	h = newTestLinks(t)
	h.db.recordErr = errors.New("db down")
	if err := h.l.Claim(ctx, h.in); err != nil || !strings.Contains(h.logs.String(), "level=ERROR") || !strings.Contains(h.logs.String(), "user_new") {
		t.Errorf("record failure = %v, logs %s", err, h.logs.String())
	}
	// The account was deleted between the lookup and the claim: the claim looks
	// again and makes a new one.
	h = newTestLinks(t)
	h.dir.acc, h.dir.again = LinkAccounts{Owned: true, UserIDs: []string{"user_old"}}, &LinkAccounts{}
	h.db.goneOnce = true
	if err := h.l.Claim(ctx, h.in); err != nil || len(h.db.recorded) != 1 ||
		strings.Join(h.db.calls, ",") != "claimable,lookup,check,claim,lookup,check,create ann@example.com,claim" {
		t.Errorf("raced = %v, calls %v", err, h.db.calls)
	}
	// Clerk still lists it: a temporary problem, after one more look.
	h = newTestLinks(t)
	h.dir.acc.Owned, h.db.claim = true, store.ErrAccountGone
	if err := h.l.Claim(ctx, h.in); !errors.Is(err, ErrAccountsUnavailable) || h.dir.lookups != 2 {
		t.Errorf("gone = %v after %d lookups", err, h.dir.lookups)
	}
}

// An existing account is never created, changed or given anything.
func TestClaimExistingAccount(t *testing.T) {
	h := newTestLinks(t)
	h.dir.acc = LinkAccounts{Owned: true, UserIDs: []string{"user_a"}, Emails: []string{"ann@example.com", "ann2@example.com"}}
	if err := h.l.Claim(context.Background(), h.in); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(h.db.calls, ","); got != "claimable,lookup,check,claim" {
		t.Errorf("calls = %s", got)
	}
	if len(h.db.got.UserIDs) != 1 || len(h.db.got.Emails) != 2 {
		t.Errorf("claim = %+v", h.db.got)
	}
}

// Another account only has the email unverified: the owner gets their own.
func TestClaimUnverifiedMatch(t *testing.T) {
	h := newTestLinks(t)
	h.dir.acc = LinkAccounts{UserIDs: []string{"user_x"}, Emails: []string{"ann@example.com", "x@example.com"}}
	if err := h.l.Claim(context.Background(), h.in); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(h.db.calls, ","); got != "claimable,lookup,check,create ann@example.com,claim" {
		t.Errorf("calls = %s", got)
	}
	// Two claims at the same time: the other one made the account.
	h = newTestLinks(t)
	h.dir.createErr, h.dir.again = ErrAccountExists, &LinkAccounts{Owned: true, UserIDs: []string{"user_a"}, Emails: []string{"ann@example.com"}}
	if err := h.l.Claim(context.Background(), h.in); err != nil || len(h.db.got.UserIDs) != 1 {
		t.Errorf("raced = %v %+v", err, h.db.got)
	}
}

// A visitor who leaves after the check still gets a finished claim.
func TestClaimFinishesWithoutVisitor(t *testing.T) {
	h := newTestLinks(t)
	ctx, cancel := context.WithCancel(context.Background())
	h.dir.onCreate = cancel
	if err := h.l.Claim(ctx, h.in); err != nil || len(h.db.audits) != 1 {
		t.Errorf("claim = %v, audits %v", err, h.db.audits)
	}
}

func TestClaimRateLimit(t *testing.T) {
	h := newTestLinks(t)
	for i := range ClaimsPerHour {
		if err := h.l.Claim(context.Background(), h.in); err != nil {
			t.Fatalf("claim %d = %v", i, err)
		}
	}
	calls := len(h.db.calls)
	var limited ErrRateLimited
	err := h.l.Claim(context.Background(), h.in)
	if !errors.As(err, &limited) || limited.RetryAfter != 20*time.Minute || len(h.db.calls) != calls {
		t.Errorf("limit = %v", err)
	}
	// Failed Turnstile checks do not use the limit up.
	h = newTestLinks(t)
	v := &fakeVerifier{err: ErrTurnstileUnavailable}
	h.l.WithTurnstile(v)
	for range ClaimsPerHour {
		_ = h.l.Claim(context.Background(), h.in)
	}
	v.err = nil
	if err := h.l.Claim(context.Background(), h.in); err != nil {
		t.Errorf("after an outage = %v", err)
	}
}

func TestLinkTokensDiffer(t *testing.T) {
	a, ha, _ := NewLinkToken()
	b, hb, _ := NewLinkToken()
	if a == b || bytes.Equal(ha, hb) || strings.ContainsAny(a+b, "+/=") {
		t.Error("tokens are not unique base64url")
	}
}
