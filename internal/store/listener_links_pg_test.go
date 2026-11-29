package store_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/baoopn/spotify-tracker/internal/domain"
	"github.com/baoopn/spotify-tracker/internal/store"
)

const linkMaxClaims = 5

type linkTest struct {
	t    *testing.T
	st   *store.Store
	pool *pgxpool.Pool
	n    int
}

func newLinkTest(t *testing.T) *linkTest {
	st, pool := pgStore(t)
	exec(t, pool, `TRUNCATE listeners, listener_links CASCADE`)
	return &linkTest{t: t, st: st, pool: pool}
}

func linkHash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// link creates a link (tied to a listener when id is not 0) and returns its
// ID and token hash.
func (x *linkTest) link(listenerID int64) (int64, []byte) {
	x.t.Helper()
	x.n++
	n := store.NewListenerLink{TokenHash: linkHash(fmt.Sprint("token-", x.n)), CreatedBy: "admin@example.com", TTL: 7 * 24 * time.Hour}
	if listenerID != 0 {
		n.ListenerID = &listenerID
	}
	l, err := x.st.CreateListenerLink(context.Background(), n, 50)
	if err != nil {
		x.t.Fatal(err)
	}
	return l.ID, n.TokenHash
}

func (x *linkTest) claim(hash []byte, email string, userIDs ...string) (store.ClaimedLink, error) {
	return x.st.ClaimListenerLink(context.Background(), store.LinkClaim{TokenHash: hash, Email: email, UserIDs: userIDs}, linkMaxClaims)
}

func (x *linkTest) mustClaim(hash []byte, email string) int64 {
	x.t.Helper()
	c, err := x.claim(hash, email)
	if err != nil {
		x.t.Fatalf("claim %s: %v", email, err)
	}
	return c.ListenerID
}

func (x *linkTest) accept(id int64, user, email string) bool {
	x.t.Helper()
	_, ok, err := x.st.AcceptListener(context.Background(), id, user, email)
	if err != nil {
		x.t.Fatalf("accept: %v", err)
	}
	return ok
}

func (x *linkTest) status(id int64) string {
	x.t.Helper()
	links, err := x.st.ListListenerLinks(context.Background())
	if err != nil {
		x.t.Fatal(err)
	}
	for _, l := range links {
		if l.ID == id {
			return l.Status
		}
	}
	return "missing"
}

func (x *linkTest) count(sql string) (n int) {
	x.t.Helper()
	if err := x.pool.QueryRow(context.Background(), sql).Scan(&n); err != nil {
		x.t.Fatal(err)
	}
	return n
}

func (x *linkTest) invited(email string, user, inv *string) int64 {
	x.t.Helper()
	l, err := x.st.CreateListener(context.Background(), store.NewListener{Email: email, InvitedBy: "admin@example.com", ClerkUserID: user, ClerkInvitationID: inv})
	if err != nil {
		x.t.Fatal(err)
	}
	return l.ID
}

func TestPGLinkClaimAndAccept(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	id, hash := x.link(0)
	if s := x.status(id); s != "open" {
		t.Errorf("status = %s", s)
	}
	if err := x.st.LinkClaimable(ctx, linkHash("nope"), "ann@example.com", linkMaxClaims); !errors.Is(err, store.ErrLinkInvalid) {
		t.Errorf("unknown token = %v", err)
	}
	if err := x.st.LinkClaimable(ctx, hash, "ann@example.com", linkMaxClaims); err != nil {
		t.Errorf("claimable = %v", err)
	}
	row := x.mustClaim(hash, "typo@example.com")
	// A claim accepts nothing and uses nothing.
	if l, err := x.st.GetListener(ctx, row); err != nil || l.Status != store.ListenerInvited || l.ClerkUserID != nil || l.AcceptedAt != nil ||
		l.InvitedBy != "admin@example.com" {
		t.Errorf("claimed row = %+v %v", l, err)
	}
	if s := x.status(id); s != "claimed" {
		t.Errorf("status = %s", s)
	}
	// The typo is fixed on the same row; the old email loses access, also for
	// a request that looked the row up before.
	if again := x.mustClaim(hash, "ann@example.com"); again != row {
		t.Errorf("second claim made row %d, want %d", again, row)
	}
	if x.accept(row, "user_t", "typo@example.com") {
		t.Error("the replaced email was accepted")
	}
	c, err := x.claim(hash, "ann@example.com")
	if err != nil || !c.Again {
		t.Errorf("repeat = %+v %v", c, err)
	}
	if n := x.count(`SELECT claims FROM listener_links`); n != 2 {
		t.Errorf("claims = %d (a repeat of the same email does not count)", n)
	}
	if !x.accept(row, "user_a", "Ann@Example.com") {
		t.Fatal("not accepted")
	}
	if s := x.status(id); s != "used" {
		t.Errorf("status = %s", s)
	}
	// Used: no more claims, and cancelling changes nothing.
	if _, err := x.claim(hash, "eve@example.com"); !errors.Is(err, store.ErrLinkInvalid) {
		t.Errorf("claim after use = %v", err)
	}
	if _, err := x.st.CancelListenerLink(ctx, id); !errors.Is(err, store.ErrLinkNotOpen) {
		t.Errorf("cancel after use = %v", err)
	}
	if l, err := x.st.ListenerForUser(ctx, "user_a", ""); err != nil || l.Status != store.ListenerActive {
		t.Errorf("listener = %+v %v", l, err)
	}
	if n := x.count(`SELECT COUNT(*) FROM listeners`); n != 1 {
		t.Errorf("rows = %d", n)
	}
}

func TestPGLinkLimits(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	_, hash := x.link(0)
	for i := range linkMaxClaims - 1 {
		x.mustClaim(hash, fmt.Sprintf("a%d@example.com", i))
	}
	// A refused attempt counts too, and changes nothing.
	if _, err := x.st.ClaimListenerLink(ctx, store.LinkClaim{TokenHash: hash, Email: "admin@example.com", Refuse: true}, linkMaxClaims); !errors.Is(err, store.ErrLinkEmail) {
		t.Errorf("refused = %v", err)
	}
	if n := x.count(`SELECT COUNT(*) FROM listeners WHERE email = 'a3@example.com'`); n != 1 {
		t.Error("a refused claim changed the row")
	}
	if _, err := x.claim(hash, "last@example.com"); !errors.Is(err, store.ErrLinkInvalid) {
		t.Errorf("sixth = %v", err)
	}
	if err := x.st.LinkClaimable(ctx, hash, "last@example.com", linkMaxClaims); !errors.Is(err, store.ErrLinkInvalid) {
		t.Errorf("sixth claimable = %v", err)
	}
	x.mustClaim(hash, "a3@example.com") // the current email still may

	// Open links are capped; ended ones do not count.
	exec(t, x.pool, `TRUNCATE listener_links`)
	first, _ := x.link(0)
	_, err := x.st.CreateListenerLink(ctx, store.NewListenerLink{TokenHash: linkHash("cap"), CreatedBy: "a", TTL: time.Hour}, 1)
	if !errors.Is(err, store.ErrTooManyLinks) {
		t.Errorf("cap = %v", err)
	}
	if _, err := x.st.CancelListenerLink(ctx, first); err != nil {
		t.Fatal(err)
	}
	l, err := x.st.CreateListenerLink(ctx, store.NewListenerLink{TokenHash: linkHash("cap"), Label: "For Ann", CreatedBy: "a", TTL: time.Hour}, 1)
	if err != nil || l.Label == nil || *l.Label != "For Ann" || l.Status != "open" || l.Email != nil || !l.ExpiresAt.After(time.Now().Add(50*time.Minute)) {
		t.Errorf("link = %+v %v", l, err)
	}
	if _, err := x.st.CancelListenerLink(ctx, 999999); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("cancel unknown = %v", err)
	}
}

func TestPGLinkEndsPendingAccess(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	for _, c := range []struct{ name, sql, status string }{
		{"cancelled", `UPDATE listener_links SET cancelled_at = now() WHERE cancelled_at IS NULL`, "cancelled"},
		{"expired", `UPDATE listener_links SET expires_at = now() - interval '1 minute'`, "expired"},
		{"pruned", `DELETE FROM listener_links`, "missing"},
	} {
		exec(t, x.pool, `TRUNCATE listeners, listener_links CASCADE`)
		id, hash := x.link(0)
		row := x.mustClaim(hash, "ann@example.com")
		exec(t, x.pool, c.sql)
		if x.accept(row, "user_a", "ann@example.com") || x.status(id) != c.status {
			t.Errorf("%s: accepted or status %s", c.name, x.status(id))
		}
		if _, err := x.claim(hash, "ann@example.com"); !errors.Is(err, store.ErrLinkInvalid) {
			t.Errorf("%s: claim = %v", c.name, err)
		}
		// A new link for the row does not revive the old claim by itself.
		_, hash2 := x.link(row)
		if x.accept(row, "user_a", "ann@example.com") {
			t.Errorf("%s: accepted before the new link was claimed", c.name)
		}
		if got := x.mustClaim(hash2, "ann@example.com"); got != row {
			t.Errorf("%s: row %d", c.name, got)
		}
		// Nor does an admin's emailed invitation depend on it.
		if _, err := x.st.SetListenerInvitation(ctx, row, "ann@example.com", "inv_9"); err != nil {
			t.Fatal(err)
		}
		exec(t, x.pool, `UPDATE listener_links SET cancelled_at = now() WHERE cancelled_at IS NULL`)
		if !x.accept(row, "user_a", "ann@example.com") {
			t.Errorf("%s: emailed invitation refused", c.name)
		}
	}
}

// A link for an emailed invitation's row.
func TestPGLinkForListener(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	row := x.invited("ann@example.com", nil, ptr("inv_1"))
	old, oldHash := x.link(row)
	id, hash := x.link(row)
	if x.status(old) != "cancelled" || x.status(id) != "open" {
		t.Errorf("links = %s, %s", x.status(old), x.status(id))
	}
	if _, err := x.claim(oldHash, "ann@example.com"); !errors.Is(err, store.ErrLinkInvalid) {
		t.Errorf("old link = %v", err)
	}
	c, err := x.claim(hash, "ann@example.com")
	if err != nil || c.ListenerID != row || c.OldInvitationID == nil || *c.OldInvitationID != "inv_1" {
		t.Fatalf("claim = %+v %v", c, err)
	}
	// The admin invited this email, so cancelling the link leaves it invited.
	if _, err := x.st.CancelListenerLink(ctx, id); err != nil {
		t.Fatal(err)
	}
	if !x.accept(row, "user_a", "ann@example.com") {
		t.Error("the admin's own invite was refused")
	}
	// Accepted, unknown: no link.
	for rid, want := range map[int64]error{row: store.ErrListenerNotPending, 99999: domain.ErrNotFound} {
		_, err := x.st.CreateListenerLink(ctx, store.NewListenerLink{TokenHash: linkHash("z"), ListenerID: &rid, CreatedBy: "a", TTL: time.Hour}, 50)
		if !errors.Is(err, want) {
			t.Errorf("link for %d = %v", rid, err)
		}
	}

	// A bound row claimed with another email is unbound and governed by the
	// link; accepting by email ends the row's links.
	row = x.invited("bob@example.com", ptr("user_b"), nil)
	id, hash = x.link(row)
	x.mustClaim(hash, "bobby@example.com")
	if x.accept(row, "user_b", "bob@example.com") {
		t.Error("the old account was accepted")
	}
	exec(t, x.pool, `UPDATE listener_links SET cancelled_at = now() WHERE id = $1`, id)
	if x.accept(row, "user_c", "bobby@example.com") {
		t.Error("accepted after the cancel")
	}
	row = x.invited("cy@example.com", nil, ptr("inv_2"))
	id, _ = x.link(row)
	if !x.accept(row, "user_cy", "cy@example.com") || x.status(id) != "cancelled" {
		t.Errorf("accept by email: link %s", x.status(id))
	}
	// Resend for an address the row no longer has.
	if _, err := x.st.SetListenerInvitation(ctx, row, "cy@example.com", "inv_3"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("active row = %v", err)
	}
	row = x.invited("di@example.com", nil, nil)
	if _, err := x.st.SetListenerInvitation(ctx, row, "other@example.com", "inv_4"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other email = %v", err)
	}
}

func TestPGLinkRefusals(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	gone := x.invited("gone@example.com", ptr("user_gone"), nil)
	if !x.accept(gone, "user_gone", "gone@example.com") {
		t.Fatal("setup")
	}
	if _, err := x.st.RevokeListener(ctx, gone); err != nil {
		t.Fatal(err)
	}
	live := x.invited("live@example.com", ptr("user_live"), nil)
	_, hash := x.link(0)
	refuse := func(name string, c store.LinkClaim) {
		t.Helper()
		exec(t, x.pool, `UPDATE listener_links SET claims = 0`)
		c.TokenHash = hash
		if _, err := x.st.ClaimListenerLink(ctx, c, linkMaxClaims); !errors.Is(err, store.ErrLinkEmail) {
			t.Errorf("%s = %v", name, err)
		}
	}
	refuse("revoked email", store.LinkClaim{Email: "gone@example.com"})
	refuse("revoked account, new email", store.LinkClaim{Email: "new@example.com", UserIDs: []string{"user_gone"}})
	refuse("revoked email on the account", store.LinkClaim{Email: "new@example.com", UserIDs: []string{"user_x"}, Emails: []string{"new@example.com", "gone@example.com"}})
	refuse("live email", store.LinkClaim{Email: "live@example.com"})
	refuse("live account", store.LinkClaim{Email: "new@example.com", UserIDs: []string{"user_live"}})
	refuse("admin", store.LinkClaim{Email: "new@example.com", Refuse: true})
	if n := x.count(`SELECT COUNT(*) FROM listeners`); n != 2 {
		t.Errorf("rows = %d", n)
	}

	// The revoked account gets the claimed email after the claim: refused when
	// accepting, even for an admin's later email to the claimed address.
	row := x.mustClaim(hash, "new@example.com")
	if x.accept(row, "user_gone", "new@example.com") {
		t.Error("a revoked account got in through a link")
	}
	if _, err := x.st.SetListenerInvitation(ctx, row, "new@example.com", "inv_1"); err != nil {
		t.Fatal(err)
	}
	if x.accept(row, "user_gone", "new@example.com") {
		t.Error("a revoked account got in through a link and a resend")
	}
	if !x.accept(row, "user_new", "new@example.com") {
		t.Error("another account was refused")
	}

	// Revoking a pending row ends its link.
	row = live
	id, hash2 := x.link(row)
	if _, err := x.st.RevokeListener(ctx, row); err != nil {
		t.Fatal(err)
	}
	if _, err := x.claim(hash2, "x@example.com"); !errors.Is(err, store.ErrLinkInvalid) || x.status(id) != "cancelled" {
		t.Errorf("claim on a revoked row = %v, %s", err, x.status(id))
	}
}

func TestPGLinkConcurrent(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	for round := range 5 {
		exec(t, x.pool, `TRUNCATE listeners, listener_links CASCADE`)
		_, hash := x.link(0)
		_, other := x.link(0)
		var wg sync.WaitGroup
		for _, c := range []struct {
			hash  []byte
			email string
		}{{hash, "a@example.com"}, {hash, "b@example.com"}, {other, "a@example.com"}, {hash, "a@example.com"}} {
			wg.Go(func() { _, _ = x.claim(c.hash, c.email) })
		}
		wg.Wait()
		if n := x.count(`SELECT COUNT(*) FROM (SELECT listener_id FROM listener_links WHERE listener_id IS NOT NULL) s`); n > 2 {
			t.Fatalf("round %d: %d claimed links", round, n)
		}
		rows, links := x.count(`SELECT COUNT(*) FROM listeners`), x.count(`SELECT COUNT(DISTINCT listener_id) FROM listener_links`)
		if rows != links {
			t.Errorf("round %d: %d rows for %d links", round, rows, links)
		}

		// An accept during a claim: the link ends with one listener, and an
		// active row keeps the email that was proven.
		exec(t, x.pool, `TRUNCATE listeners, listener_links CASCADE`)
		_, hash = x.link(0)
		row := x.mustClaim(hash, "a@example.com")
		var accepted bool
		var claimErr error
		wg.Go(func() { _, accepted, _ = x.st.AcceptListener(ctx, row, "user_a", "a@example.com") })
		wg.Go(func() { _, claimErr = x.claim(hash, "b@example.com") })
		wg.Wait()
		l, err := x.st.GetListener(ctx, row)
		if err != nil || accepted == (claimErr == nil) || x.count(`SELECT COUNT(*) FROM listeners`) != 1 {
			t.Errorf("round %d: accepted %v, claim %v", round, accepted, claimErr)
		}
		if accepted && (l.Email != "a@example.com" || l.Status != store.ListenerActive) || !accepted && l.Status != store.ListenerInvited {
			t.Errorf("round %d: row %+v", round, l)
		}
	}
}

func TestPGRegrant(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	if _, err := x.st.RegrantListener(ctx, 99999, store.Regrant{}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown = %v", err)
	}
	_, hash := x.link(0)
	row := x.mustClaim(hash, "ann@example.com")
	if !x.accept(row, "user_a", "ann@example.com") {
		t.Fatal("setup")
	}
	if _, err := x.st.RegrantListener(ctx, row, store.Regrant{Active: true}); !errors.Is(err, store.ErrListenerNotRevoked) {
		t.Errorf("active = %v", err)
	}
	revoke := func(id int64) {
		t.Helper()
		if _, err := x.st.RevokeListener(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	revoke(row)
	before, _ := x.st.GetListener(ctx, row)
	l, err := x.st.RegrantListener(ctx, row, store.Regrant{Active: true})
	if err != nil || l.ID != row || l.Status != store.ListenerActive || l.RevokedAt != nil || !l.AcceptedAt.Equal(*before.AcceptedAt) {
		t.Errorf("active regrant = %+v %v", l, err)
	}
	// Back to invited: unbound, and the link rules no longer apply.
	revoke(row)
	l, err = x.st.RegrantListener(ctx, row, store.Regrant{ClerkInvitationID: ptr("inv_1")})
	if err != nil || l.Status != store.ListenerInvited || l.ClerkUserID != nil || l.AcceptedAt != nil || *l.ClerkInvitationID != "inv_1" {
		t.Errorf("invited regrant = %+v %v", l, err)
	}
	if !x.accept(row, "user_a", "ann@example.com") {
		t.Error("re-granted person refused")
	}
	// A live row has the email, or the Clerk user.
	revoke(row)
	x.invited("ann@example.com", nil, nil)
	if _, err := x.st.RegrantListener(ctx, row, store.Regrant{Active: true}); !errors.Is(err, store.ErrListenerExists) {
		t.Errorf("email taken = %v", err)
	}
	exec(t, x.pool, `DELETE FROM listeners WHERE id <> $1`, row)
	x.invited("ann2@example.com", ptr("user_a"), nil)
	if _, err := x.st.RegrantListener(ctx, row, store.Regrant{Active: true}); !errors.Is(err, store.ErrListenerExists) {
		t.Errorf("user taken = %v", err)
	}
	// A row that was never accepted cannot become active.
	b := x.invited("bob@example.com", ptr("user_b"), nil)
	revoke(b)
	if _, err := x.st.RegrantListener(ctx, b, store.Regrant{Active: true}); err == nil {
		t.Error("the CHECK constraint was not respected")
	}
	if l, err := x.st.RegrantListener(ctx, b, store.Regrant{ClerkUserID: ptr("user_b")}); err != nil || l.Status != store.ListenerInvited || *l.ClerkUserID != "user_b" {
		t.Errorf("bound regrant = %+v %v", l, err)
	}
}

func TestPGPruneListenerLinks(t *testing.T) {
	x := newLinkTest(t)
	keep, _ := x.link(0)
	for _, set := range []string{`used_at = now() - interval '91 days'`, `cancelled_at = now() - interval '91 days'`,
		`expires_at = now() - interval '91 days'`, `cancelled_at = now() - interval '91 days', expires_at = now() + interval '1 day'`} {
		id, _ := x.link(0)
		exec(t, x.pool, `UPDATE listener_links SET `+set+` WHERE id = $1`, id)
	}
	recent, _ := x.link(0)
	exec(t, x.pool, `UPDATE listener_links SET used_at = now() - interval '89 days', expires_at = now() - interval '95 days' WHERE id = $1`, recent)
	n, _, err := x.st.PruneListenerLinks(context.Background(), 90*24*time.Hour)
	if err != nil || n != 4 || x.status(keep) == "missing" || x.status(recent) == "missing" {
		t.Errorf("pruned %d %v", n, err)
	}
}
