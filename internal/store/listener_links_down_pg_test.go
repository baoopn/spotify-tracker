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

// A row an older instance inserts during a rolling deploy is an admin's
// invite, never one that only links made.
func TestPGRollingDeployRow(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	old := func() (row int64) {
		t.Helper()
		x.resetLinks()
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
	old()
	exec(t, x.pool, `UPDATE listeners SET accepted_at = NULL`)
	if _, rows, err := x.st.PruneListenerLinks(ctx, time.Hour); err != nil || rows != 0 {
		t.Errorf("pruned %d %v", rows, err)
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
		x.resetLinks()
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
	x.resetLinks()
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
