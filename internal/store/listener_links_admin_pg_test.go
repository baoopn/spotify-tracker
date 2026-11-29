package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/baoopn/spotify-tracker/internal/domain"
	"github.com/baoopn/spotify-tracker/internal/store"
)

// Repeating a claim leaves an invitation the admin sent since alone; a first
// claim, or another email, replaces it.
func TestPGLinkRepeatKeepsInvitation(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	_, hash := x.link(0)
	row := x.mustClaim(hash, "ann@example.com")
	if _, err := x.st.SetListenerInvitation(ctx, row, "ann@example.com", "inv_1"); err != nil {
		t.Fatal(err)
	}
	c, err := x.claim(hash, "ann@example.com")
	if err != nil || !c.Again || c.OldInvitationID != nil {
		t.Errorf("repeat = %+v %v", c, err)
	}
	if l, _ := x.st.GetListener(ctx, row); l.ClerkInvitationID == nil || *l.ClerkInvitationID != "inv_1" {
		t.Errorf("invitation = %v", l.ClerkInvitationID)
	}
	exec(t, x.pool, endLinks)
	if !x.accept(row, "user_a", "ann@example.com") {
		t.Error("the re-sent invitation became unusable")
	}

	// The first claim of a link for an emailed row still revokes, and so does
	// another email.
	row = x.invited("bob@example.com", nil, ptr("inv_2"))
	_, hash = x.link(row)
	if c, err := x.claim(hash, "bob@example.com"); err != nil || c.OldInvitationID == nil || *c.OldInvitationID != "inv_2" {
		t.Errorf("first claim = %+v %v", c, err)
	}
	if _, err := x.st.SetListenerInvitation(ctx, row, "bob@example.com", "inv_3"); err != nil {
		t.Fatal(err)
	}
	if c, err := x.claim(hash, "bobby@example.com"); err != nil || c.OldInvitationID == nil || *c.OldInvitationID != "inv_3" {
		t.Errorf("other email = %+v %v", c, err)
	}
}

// An admin's own invitee, whose link was claimed with another email and then
// back, does not depend on the link.
func TestPGLinkClaimedBack(t *testing.T) {
	x := newLinkTest(t)
	for name, user := range map[string]*string{"emailed": nil, "existing account": ptr("user_b")} {
		exec(t, x.pool, `TRUNCATE listeners, listener_links CASCADE`)
		row := x.invited("ann@example.com", user, nil)
		id, hash := x.link(row)
		x.mustClaim(hash, "typo@example.com")
		if x.accept(row, "user_b", "ann@example.com") {
			t.Errorf("%s: the replaced email was accepted", name)
		}
		x.mustClaim(hash, "ann@example.com")
		if _, err := x.st.CancelListenerLink(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		// A bound account may have the email as a second address.
		email := "ann@example.com"
		if user != nil {
			email = "primary@example.com"
		}
		if !x.accept(row, "user_b", email) {
			t.Errorf("%s: cancelling the link ended the admin's own invite", name)
		}
	}
}

// Get link and Resend never bring a revoked person back.
func TestPGRevokedRowNeedsRegrant(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	old := x.invited("ann@example.com", nil, nil)
	if _, err := x.st.RevokeListener(ctx, old); err != nil {
		t.Fatal(err)
	}
	row := x.invited("ann@example.com", nil, ptr("inv_1")) // invited again by email
	_, err := x.st.CreateListenerLink(ctx, store.NewListenerLink{TokenHash: linkHash("r"), ListenerID: &row, CreatedBy: "a", TTL: time.Hour}, 50)
	if !errors.Is(err, store.ErrListenerWasRevoked) {
		t.Errorf("link = %v", err)
	}
	gone := x.invited("gone@example.com", ptr("user_gone"), nil)
	if _, err := x.st.RevokeListener(ctx, gone); err != nil {
		t.Fatal(err)
	}
	row = x.invited("new@example.com", ptr("user_gone"), nil)
	_, err = x.st.CreateListenerLink(ctx, store.NewListenerLink{TokenHash: linkHash("r"), ListenerID: &row, CreatedBy: "a", TTL: time.Hour}, 50)
	if !errors.Is(err, store.ErrListenerWasRevoked) {
		t.Errorf("link for a revoked account = %v", err)
	}
	for _, c := range []struct {
		email, user string
		want        bool
	}{{"ann@example.com", "", true}, {"x@example.com", "user_gone", true}, {"x@example.com", "user_x", false}, {"x@example.com", "", false}} {
		if got, err := x.st.WasRevoked(ctx, c.email, c.user); err != nil || got != c.want {
			t.Errorf("%+v = %v %v", c, got, err)
		}
	}
}

func TestPGApproveListener(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	_, hash := x.link(0)
	row := x.mustClaim(hash, "ann@example.com")
	if _, err := x.st.ApproveListener(ctx, row, "other@example.com", "user_a"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other email = %v", err)
	}
	l, err := x.st.ApproveListener(ctx, row, "ann@example.com", "user_a")
	if err != nil || l.ViaLink || l.ClerkUserID == nil || *l.ClerkUserID != "user_a" || l.ClerkInvitationID != nil {
		t.Fatalf("approved = %+v %v", l, err)
	}
	exec(t, x.pool, endLinks)
	// The admin's own now: another link cannot take it over.
	_, hash = x.link(0)
	if _, err := x.claim(hash, "ann@example.com"); !errors.Is(err, store.ErrLinkEmail) {
		t.Errorf("takeover = %v", err)
	}
	if !x.accept(row, "user_a", "primary@example.com") {
		t.Error("not accepted")
	}
	if _, err := x.st.ApproveListener(ctx, row, "ann@example.com", "user_a"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("active row = %v", err)
	}
	b := x.invited("bob@example.com", nil, nil)
	if _, err := x.st.ApproveListener(ctx, b, "bob@example.com", "user_a"); !errors.Is(err, store.ErrListenerExists) {
		t.Errorf("taken account = %v", err)
	}
}

// A check tells what a claim would do and changes nothing, except that a
// refused attempt counts.
func TestPGLinkCheck(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	id, hash := x.link(0)
	c := store.LinkClaim{TokenHash: hash, Email: "ann@example.com"}
	if err := x.st.CheckListenerClaim(ctx, c, linkMaxClaims); err != nil {
		t.Errorf("check = %v", err)
	}
	if x.status(id) != "open" || x.count(`SELECT COUNT(*) FROM listeners`) != 0 || x.count(`SELECT claims FROM listener_links`) != 0 {
		t.Error("a check changed something")
	}
	c.Refuse = true
	if err := x.st.CheckListenerClaim(ctx, c, linkMaxClaims); !errors.Is(err, store.ErrLinkEmail) || x.count(`SELECT claims FROM listener_links`) != 1 {
		t.Errorf("refused = %v", err)
	}
	exec(t, x.pool, endLinks)
	if err := x.st.CheckListenerClaim(ctx, c, linkMaxClaims); !errors.Is(err, store.ErrLinkInvalid) {
		t.Errorf("ended = %v", err)
	}
}

// Rows only links made go with their links; everyone else stays.
func TestPGPruneLeftRows(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	const age = `UPDATE listener_links SET created_at = now() - interval '100 days', expires_at = now() - interval '91 days' WHERE used_at IS NULL`
	claimed := func(email string) int64 {
		_, hash := x.link(0)
		return x.mustClaim(hash, email)
	}
	left := claimed("left@example.com")
	accepted, resent, revoked := claimed("accepted@example.com"), claimed("resent@example.com"), claimed("revoked@example.com")
	if !x.accept(accepted, "user_a", "accepted@example.com") {
		t.Fatal("setup")
	}
	if _, err := x.st.SetListenerInvitation(ctx, resent, "resent@example.com", "inv_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := x.st.RevokeListener(ctx, revoked); err != nil {
		t.Fatal(err)
	}
	adminRow := x.invited("admin-invited@example.com", nil, ptr("inv_2"))
	_, hash := x.link(adminRow)
	x.mustClaim(hash, "changed@example.com")
	exec(t, x.pool, age)
	open := claimed("open@example.com")
	recent := claimed("recent@example.com")
	exec(t, x.pool, `UPDATE listener_links SET expires_at = now() - interval '1 day' WHERE listener_id = $1`, recent)
	if _, _, err := x.st.PruneListenerLinks(ctx, 90*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := x.st.GetListener(ctx, left); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("left row = %v", err)
	}
	for _, id := range []int64{accepted, resent, revoked, adminRow, open, recent} {
		if l, err := x.st.GetListener(ctx, id); err != nil {
			t.Errorf("row %d = %+v %v", id, l, err)
		}
	}
}

// A row a takeover deleted before the sign-in accepts it is just not found.
func TestPGAcceptDeletedRow(t *testing.T) {
	x := newLinkTest(t)
	if _, _, err := x.st.AcceptListener(context.Background(), 999, "user_a", "a@example.com"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("accept = %v", err)
	}
}
