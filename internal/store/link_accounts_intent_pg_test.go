package store_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/baoopn/spotify-tracker/internal/store"
	"github.com/baoopn/spotify-tracker/migrations"
)

// actions lists the audit entries about a Clerk account, in order.
func (x *linkTest) actions(id string) string {
	x.t.Helper()
	rows, err := x.pool.Query(context.Background(), `SELECT action FROM admin_audit WHERE actor = 'system' AND detail->>'clerk_user_id' = $1 ORDER BY id`, id)
	if err != nil {
		x.t.Fatal(err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		x.t.Fatal(err)
	}
	return strings.ReplaceAll(strings.Join(list, ","), "listener.unused_account_", "")
}

// ambiguous leaves user_typo with a delete whose outcome is unknown.
func (x *linkTest) ambiguous() (hash []byte) {
	x.t.Helper()
	hash = x.left()
	exec(x.t, x.pool, `DELETE FROM admin_audit WHERE actor = 'system'`)
	if len(x.ripen()) != 1 {
		x.t.Fatal("setup")
	}
	timeout := errors.New("timeout")
	if asked, err := x.decide("user_typo", store.LinkAccountVerdict{Gone: true}, timeout); !asked || !errors.Is(err, timeout) || x.state("user_typo") != "deleting" {
		x.t.Fatalf("ambiguous: %v %v %s", asked, err, x.state("user_typo"))
	}
	return hash
}

func (x *linkTest) resolve(v store.LinkAccountVerdict, verr error) error {
	return x.st.ResolveLinkDelete(context.Background(), "user_typo", func(a store.LinkAccount) (store.LinkAccountVerdict, error) {
		if a.Email != "typo@example.com" {
			x.t.Errorf("account = %+v", a)
		}
		return v, verr
	})
}

func TestPGDeleteIntent(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	// The normal case: intent and outcome are both audited, once.
	x.left()
	exec(t, x.pool, `DELETE FROM admin_audit WHERE actor = 'system'`)
	x.ripen()
	if _, err := x.decide("user_typo", store.LinkAccountVerdict{Gone: true}, nil); err != nil || x.actions("user_typo") != "deleting,deleted" {
		t.Errorf("deleted: %v %s", err, x.actions("user_typo"))
	}
	// Found gone without a delete of ours: nothing is audited.
	x.left()
	exec(t, x.pool, `DELETE FROM admin_audit WHERE actor = 'system'`)
	x.ripen()
	err := x.st.DecideLinkAccount(ctx, "user_typo", time.Hour, func(store.LinkAccount, store.DeleteIntent) (store.LinkAccountVerdict, error) {
		return store.LinkAccountVerdict{Gone: true}, nil
	})
	if err != nil || x.state("user_typo") != "deleted" || x.actions("user_typo") != "" {
		t.Errorf("gone before: %v %s %s", err, x.state("user_typo"), x.actions("user_typo"))
	}
	// Refused by Clerk: the intent is over, the account a candidate.
	x.left()
	x.ripen()
	err = x.st.DecideLinkAccount(ctx, "user_typo", time.Hour, func(_ store.LinkAccount, intent store.DeleteIntent) (store.LinkAccountVerdict, error) {
		return store.LinkAccountVerdict{}, intent(ctx)
	})
	if err != nil || x.state("user_typo") != "candidate" {
		t.Errorf("refused: %v %s", err, x.state("user_typo"))
	}

	// Ambiguous: no second delete before it is resolved, and nobody is bound.
	hash := x.ambiguous()
	if asked, _ := x.decide("user_typo", store.LinkAccountVerdict{Gone: true}, nil); asked || len(x.ripen()) != 0 {
		t.Error("an unresolved delete was decided again")
	}
	if ids, err := x.st.UnresolvedLinkDeletes(ctx, time.Minute, 10); err != nil || len(ids) != 0 {
		t.Errorf("resolved too early: %v %v", ids, err)
	}
	if ids, err := x.st.UnresolvedLinkDeletes(ctx, 0, 10); err != nil || len(ids) != 1 {
		t.Errorf("unresolved = %v %v", ids, err)
	}
	row := x.invited("other@example.com", nil, nil)
	for name, use := range map[string]func() error{
		"invite": func() error {
			_, err := x.st.CreateListener(ctx, store.NewListener{Email: "typo@example.com", InvitedBy: "a", ClerkUserID: ptr("user_typo")})
			return err
		},
		"resend": func() error {
			_, err := x.st.ApproveListener(ctx, row, "other@example.com", "user_typo")
			return err
		},
		"claim": func() error {
			_, err := x.claim(hash, "typo@example.com", "user_typo")
			return err
		},
		"sign-in": func() error {
			_, _, err := x.st.AcceptListener(ctx, row, "user_typo", "other@example.com")
			return err
		},
	} {
		if err := use(); !errors.Is(err, store.ErrAccountGone) {
			t.Errorf("%s with an account that may be gone = %v", name, err)
		}
	}
	// Reading it fails: still unresolved.
	if err := x.resolve(store.LinkAccountVerdict{}, errors.New("clerk down")); err == nil || x.state("user_typo") != "deleting" {
		t.Errorf("read error: %v %s", err, x.state("user_typo"))
	}
	// Gone: our deletion, audited as such, exactly once.
	if err := x.resolve(store.LinkAccountVerdict{Gone: true}, nil); err != nil || x.state("user_typo") != "deleted" || x.actions("user_typo") != "deleting,deleted" {
		t.Errorf("gone: %v %s %s", err, x.state("user_typo"), x.actions("user_typo"))
	}
	if err := x.resolve(store.LinkAccountVerdict{Gone: true}, nil); err != nil || x.actions("user_typo") != "deleting,deleted" {
		t.Errorf("again: %v %s", err, x.actions("user_typo"))
	}

	// Still there and untouched: a candidate again, which can be bound.
	hash = x.ambiguous()
	if err := x.resolve(store.LinkAccountVerdict{}, nil); err != nil || x.state("user_typo") != "candidate" {
		t.Errorf("untouched: %v %s", err, x.state("user_typo"))
	}
	if _, err := x.claim(hash, "typo@example.com", "user_typo"); err != nil {
		t.Errorf("claim after = %v", err)
	}
	// Used in Clerk by now, or used here, or kept meanwhile: kept.
	x.ambiguous()
	if err := x.resolve(store.LinkAccountVerdict{Kept: "last_sign_in_at"}, nil); err != nil || x.state("user_typo") != "kept last_sign_in_at" {
		t.Errorf("used in Clerk: %v %s", err, x.state("user_typo"))
	}
	hash = x.ambiguous()
	x.mustClaim(hash, "typo@example.com")
	if err := x.resolve(store.LinkAccountVerdict{}, nil); err != nil || x.state("user_typo") != "kept in use" {
		t.Errorf("used here: %v %s", err, x.state("user_typo"))
	}
	x.ambiguous()
	x.invited("typo@example.com", nil, ptr("inv_1")) // an invitation binds nobody
	if err := x.resolve(store.LinkAccountVerdict{}, nil); err != nil || x.state("user_typo") != "kept invited" {
		t.Errorf("invited: %v %s", err, x.state("user_typo"))
	}
	if x.actions("user_typo") != "deleting" {
		t.Errorf("audited %s", x.actions("user_typo"))
	}
}

// Accounts that keep failing are tried after the others.
func TestPGRipeOrder(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	x.resetAccounts()
	for _, id := range []string{"a", "b", "c"} {
		x.account(id, id+"@example.com", nil)
	}
	x.ripen()
	for _, id := range []string{"a", "b"} {
		if err := x.st.TouchLinkAccount(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if ids, err := x.st.RipeLinkAccounts(ctx, time.Hour, 2); err != nil || strings.Join(ids, ",") != "c,a" {
		t.Errorf("order = %v %v", ids, err)
	}
}

// "An admin invited this email" outlives whatever the row says later, and
// holds for accounts recorded afterwards.
func TestPGInvitedEmailIsDurable(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	for name, overwrite := range map[string]func(row int64) error{
		"resend": func(row int64) error {
			_, err := x.st.SetListenerInvitation(ctx, row, "new@example.com", "inv_2")
			return err
		},
		"resend to an account": func(row int64) error {
			_, err := x.st.ApproveListener(ctx, row, "new@example.com", "user_new")
			return err
		},
	} {
		x.resetAccounts()
		row := x.invited("ann@example.com", nil, nil)
		_, hash := x.link(row)
		x.mustClaim(hash, "new@example.com")
		if err := overwrite(row); err != nil {
			t.Fatal(err)
		}
		// The row no longer knows ann; her account is recorded only now.
		x.account("user_ann", "ann@example.com", nil)
		if x.state("user_ann") != "kept invited" || len(x.ripen()) != 0 {
			t.Errorf("%s: %s", name, x.state("user_ann"))
		}
	}
	// Bound once, then the row moved on.
	x.resetAccounts()
	x.account("user_b", "b@example.com", nil)
	_, hash := x.link(0)
	row := x.mustClaim(hash, "c@example.com")
	if !x.accept(row, "user_b", "c@example.com") {
		t.Fatal("setup")
	}
	if _, err := x.st.RevokeListener(ctx, row); err != nil {
		t.Fatal(err)
	}
	if _, err := x.st.RegrantListener(ctx, row, store.Regrant{ClerkUserID: ptr("user_c")}); err != nil {
		t.Fatal(err)
	}
	if x.ripen(); x.state("user_b") != "kept invited" {
		t.Errorf("bound once: %s", x.state("user_b"))
	}
}

// A row an older instance inserts during a rolling deploy is an admin's
// invite, never one that only links made.
func TestPGRollingDeployRow(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	old := func() (row int64) {
		t.Helper()
		x.resetAccounts()
		if err := x.pool.QueryRow(ctx, `INSERT INTO listeners (email, invited_by) VALUES ('ann@example.com', 'a') RETURNING id`).Scan(&row); err != nil {
			t.Fatal(err)
		}
		return row
	}
	old()
	_, hash := x.link(0)
	if _, err := x.claim(hash, "ann@example.com"); !errors.Is(err, store.ErrLinkEmail) {
		t.Errorf("taken over: %v", err)
	}
	row := old()
	_, hash = x.link(row)
	x.mustClaim(hash, "typo@example.com")
	x.mustClaim(hash, "ann@example.com")
	exec(t, x.pool, endLinks)
	if !x.accept(row, "user_a", "ann@example.com") {
		t.Error("the admin's invite depends on a link")
	}
	row = old()
	exec(t, x.pool, `UPDATE listeners SET accepted_at = NULL`)
	if _, rows, err := x.st.PruneListenerLinks(ctx, time.Hour); err != nil || rows != 0 {
		t.Errorf("pruned %d %v", rows, err)
	}
	x.account("user_ann", "ann@example.com", nil)
	exec(t, x.pool, `UPDATE listeners SET status = 'revoked', revoked_at = now() WHERE id = $1`, row)
	if len(x.ripen()) != 0 || x.state("user_ann") != "kept invited" {
		t.Errorf("account: %s", x.state("user_ann"))
	}
	// Even when nothing wrote the row since.
	x.resetAccounts()
	x.account("user_ann", "ann@example.com", nil)
	x.ripen()
	exec(t, x.pool, `INSERT INTO listeners (email, invited_by, status, revoked_at) VALUES ('ann@example.com', 'a', 'revoked', now())`)
	if asked, _ := x.decide("user_ann", store.LinkAccountVerdict{Gone: true}, nil); asked {
		t.Error("decided about an admin's invitee")
	}
}

// afterDown runs the real Down migration in a transaction that is rolled
// back, and returns the rows it leaves.
func (x *linkTest) afterDown() []string {
	x.t.Helper()
	ctx := context.Background()
	raw, err := migrations.FS.ReadFile("00026_listener_links.sql")
	if err != nil {
		x.t.Fatal(err)
	}
	_, down, _ := strings.Cut(string(raw), "-- +goose Down")
	tx, err := x.pool.Begin(ctx)
	if err != nil {
		x.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, down); err != nil {
		x.t.Fatal(err)
	}
	rows, err := tx.Query(ctx, `SELECT email || ' ' || status || ' ' || COALESCE(clerk_user_id, '-') FROM listeners ORDER BY 1`)
	if err != nil {
		x.t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		x.t.Fatal(err)
	}
	return got
}

// Claims that moved several rows: an account goes to one of them, and emails
// that rows vacate are free for the others.
func TestPGListenerLinksDownConflicts(t *testing.T) {
	x := newLinkTest(t)
	for _, c := range []struct {
		name string
		rows string // email, status, invited_email, invited_user_id, clerk_user_id
		want []string
	}{
		{"one account, two invites", `('y1@example.com', 'a@example.com', 'user_u'), ('y2@example.com', 'b@example.com', 'user_u')`,
			[]string{"a@example.com invited user_u", "b@example.com invited -"}},
		{"swapped", `('y@example.com', 'x@example.com', 'user_x'), ('x@example.com', 'y@example.com', 'user_y')`,
			[]string{"x@example.com invited user_x", "y@example.com invited user_y"}},
		{"a circle of three", `('b@example.com', 'a@example.com', NULL), ('c@example.com', 'b@example.com', NULL), ('a@example.com', 'c@example.com', NULL)`,
			[]string{"a@example.com invited -", "b@example.com invited -", "c@example.com invited -"}},
		{"a chain", `('b@example.com', 'a@example.com', NULL), ('c@example.com', 'b@example.com', NULL)`,
			[]string{"a@example.com invited -", "b@example.com invited -"}},
		// The same email twice: the first row gets it, the other ends.
		{"one email, two rows", `('y1@example.com', 'a@example.com', 'user_u'), ('y2@example.com', 'a@example.com', 'user_u')`,
			[]string{"a@example.com invited user_u", "y2@example.com revoked -"}},
		// The row that ends holds the other's email, and its account.
		{"an ended row in the way", `('y1@example.com', 'a@example.com', NULL), ('b@example.com', 'a@example.com', 'user_u'), ('y3@example.com', 'b@example.com', 'user_u')`,
			[]string{"a@example.com invited -", "b@example.com invited user_u", "b@example.com revoked -"}},
	} {
		x.resetAccounts()
		exec(t, x.pool, `INSERT INTO listeners (email, invited_email, invited_user_id, invited_by, status, via_link)
			SELECT v.*, 'a', 'invited', true FROM (VALUES `+c.rows+`) v`)
		if got := x.afterDown(); strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s:\n%s", c.name, strings.Join(got, "\n"))
		}
	}
}

// The Down migration gives rows the email the admin invited back, and removes
// only what links made.
func TestPGListenerLinksDown(t *testing.T) {
	x := newLinkTest(t)
	x.resetAccounts()
	exec(t, x.pool, `INSERT INTO listeners (email, invited_by, status, via_link, invited_email, invited_user_id, clerk_user_id, accepted_at) VALUES
		('left@example.com', 'a', 'invited', true, NULL, NULL, NULL, NULL),
		('typo@example.com', 'a', 'invited', true, 'ann@example.com', 'user_ann', NULL, NULL),
		('plain@example.com', 'a', 'invited', false, 'plain@example.com', NULL, NULL, NULL),
		('rolling@example.com', 'a', 'invited', false, NULL, NULL, NULL, NULL),
		('resent@example.com', 'a', 'invited', true, 'resent@example.com', NULL, NULL, NULL),
		('active@example.com', 'a', 'active', true, NULL, NULL, 'user_x', now()),
		('taken@example.com', 'a', 'invited', false, 'taken@example.com', NULL, NULL, NULL),
		('other@example.com', 'a', 'invited', true, 'taken@example.com', NULL, NULL, NULL),
		('bound@example.com', 'a', 'active', false, 'bound@example.com', NULL, 'user_dup', now()),
		('dup@example.com', 'a', 'invited', true, 'first@example.com', 'user_dup', NULL, NULL)`)
	got := x.afterDown()
	want := []string{"active@example.com active user_x", "ann@example.com invited user_ann", "bound@example.com active user_dup",
		"first@example.com invited -", "other@example.com revoked -", "plain@example.com invited -", "resent@example.com invited -",
		"rolling@example.com invited -", "taken@example.com invited -"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("after Down:\n%s", strings.Join(got, "\n"))
	}
}
