package store_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/baoopn/spotify-tracker/internal/store"
)

const endLinks = `UPDATE listener_links SET cancelled_at = now() WHERE used_at IS NULL AND cancelled_at IS NULL`

// reset clears the tables and leaves a pending row that a link made for
// ann@example.com. The link is still open.
func (x *linkTest) reset() (row int64) {
	x.t.Helper()
	exec(x.t, x.pool, `TRUNCATE listeners, listener_links CASCADE`)
	_, hash := x.link(0)
	return x.mustClaim(hash, "ann@example.com")
}

func TestPGLinkTakeover(t *testing.T) {
	x := newLinkTest(t)
	for name, sql := range map[string]string{"cancelled": endLinks, "pruned": `DELETE FROM listener_links`,
		"expired": `UPDATE listener_links SET expires_at = now() - interval '1 minute'`} {
		row := x.reset()
		exec(t, x.pool, sql)
		id, hash := x.link(0)
		if got := x.mustClaim(hash, "ann@example.com"); got != row || x.status(id) != "claimed" {
			t.Errorf("%s: row %d, want %d, link %s", name, got, row, x.status(id))
		}
		// Rebound: the new link governs it.
		if !x.accept(row, "user_a", "ann@example.com") || x.status(id) != "used" {
			t.Errorf("%s: not accepted, link %s", name, x.status(id))
		}
		if n := x.count(`SELECT COUNT(*) FROM listeners`); n != 1 {
			t.Errorf("%s: %d rows", name, n)
		}
	}
	// And the new link's end ends it again.
	row := x.reset()
	exec(t, x.pool, endLinks)
	_, hash := x.link(0)
	x.mustClaim(hash, "ann@example.com")
	exec(t, x.pool, endLinks)
	if x.accept(row, "user_a", "ann@example.com") {
		t.Error("accepted after the new link ended")
	}
}

// A link that already has a row keeps it: one person, one row, and the ended
// link is still listed as ended.
func TestPGLinkTakeoverWithOwnRow(t *testing.T) {
	x := newLinkTest(t)
	x.reset()
	exec(t, x.pool, endLinks)
	id, hash := x.link(0)
	own := x.mustClaim(hash, "typo@example.com")
	if got := x.mustClaim(hash, "ann@example.com"); got != own {
		t.Errorf("row %d, want %d", got, own)
	}
	if x.count(`SELECT COUNT(*) FROM listeners`) != 1 || x.count(`SELECT COUNT(*) FROM listener_links WHERE cancelled_at IS NOT NULL`) != 1 {
		t.Error("the left row stays, or its link is gone")
	}
	if !x.accept(own, "user_a", "ann@example.com") || x.status(id) != "used" {
		t.Errorf("not accepted, link %s", x.status(id))
	}
	// Also for the row of an admin's own invite.
	x.reset()
	exec(t, x.pool, endLinks)
	row := x.invited("anna@example.com", nil, ptr("inv_1"))
	_, hash = x.link(row)
	c, err := x.claim(hash, "ann@example.com")
	if err != nil || c.ListenerID != row || *c.OldInvitationID != "inv_1" || x.count(`SELECT COUNT(*) FROM listeners`) != 1 {
		t.Errorf("admin row = %+v %v", c, err)
	}
}

func TestPGLinkNoTakeover(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	for name, setup := range map[string]func(){
		"open link": func() { x.reset() },
		"fresh link for the row": func() {
			row := x.reset()
			exec(t, x.pool, endLinks)
			x.link(row)
		},
		"admin invite": func() {
			exec(t, x.pool, `TRUNCATE listeners, listener_links CASCADE`)
			x.invited("ann@example.com", nil, ptr("inv_1"))
		},
		"admin invite, existing account": func() {
			exec(t, x.pool, `TRUNCATE listeners, listener_links CASCADE`)
			x.invited("ann@example.com", ptr("user_a"), nil)
		},
		"admin invite claimed by its own ended link": func() {
			exec(t, x.pool, `TRUNCATE listeners, listener_links CASCADE`)
			_, hash := x.link(x.invited("ann@example.com", nil, ptr("inv_1")))
			x.mustClaim(hash, "ann@example.com")
			exec(t, x.pool, endLinks)
		},
		"admin invite whose link changed the email back": func() {
			exec(t, x.pool, `TRUNCATE listeners, listener_links CASCADE`)
			_, hash := x.link(x.invited("ann@example.com", nil, ptr("inv_1")))
			x.mustClaim(hash, "other@example.com")
			x.mustClaim(hash, "ann@example.com")
			exec(t, x.pool, endLinks)
		},
		"resent by an admin": func() {
			row := x.reset()
			if _, err := x.st.SetListenerInvitation(ctx, row, "ann@example.com", "inv_1"); err != nil {
				t.Fatal(err)
			}
			exec(t, x.pool, endLinks)
		},
		"resent by an admin, then claimed again": func() {
			row := x.reset()
			if _, err := x.st.SetListenerInvitation(ctx, row, "ann@example.com", "inv_1"); err != nil {
				t.Fatal(err)
			}
			_, hash := x.link(row)
			x.mustClaim(hash, "ann@example.com")
			exec(t, x.pool, endLinks)
		},
		"accepted": func() {
			if !x.accept(x.reset(), "user_a", "ann@example.com") {
				t.Fatal("setup")
			}
		},
		"revoked": func() {
			if _, err := x.st.RevokeListener(ctx, x.reset()); err != nil {
				t.Fatal(err)
			}
		},
		"re-granted": func() {
			row := x.reset()
			if _, err := x.st.RevokeListener(ctx, row); err != nil {
				t.Fatal(err)
			}
			if _, err := x.st.RegrantListener(ctx, row, store.Regrant{}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		setup()
		_, hash := x.link(0)
		if _, err := x.claim(hash, "ann@example.com"); !errors.Is(err, store.ErrLinkEmail) {
			t.Errorf("%s = %v", name, err)
		}
	}
	// The other refusals still hold for an ended row.
	row := x.reset()
	exec(t, x.pool, endLinks)
	revoked := x.invited("gone@example.com", ptr("user_gone"), nil)
	if _, err := x.st.RevokeListener(ctx, revoked); err != nil {
		t.Fatal(err)
	}
	_, hash := x.link(0)
	if _, err := x.claim(hash, "ann@example.com", "user_gone"); !errors.Is(err, store.ErrLinkEmail) {
		t.Errorf("revoked account = %v", err)
	}
	if _, err := x.st.ClaimListenerLink(ctx, store.LinkClaim{TokenHash: hash, Email: "ann@example.com", Refuse: true}, linkMaxClaims); !errors.Is(err, store.ErrLinkEmail) {
		t.Errorf("admin = %v", err)
	}
	if n := x.count(`SELECT COUNT(*) FROM listener_links WHERE claimed_email IS NOT NULL AND cancelled_at IS NULL`); n != 0 {
		t.Errorf("a refused claim took row %d over", row)
	}
}

func TestPGLinkTakeoverRaces(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	for round := range 8 {
		// Two new links for the same left email: one gets it.
		row := x.reset()
		exec(t, x.pool, endLinks)
		_, h1 := x.link(0)
		_, h2 := x.link(0)
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, h := range [][]byte{h1, h2} {
			wg.Go(func() { _, errs[i] = x.claim(h, "ann@example.com") })
		}
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) || x.count(`SELECT COUNT(*) FROM listeners`) != 1 {
			t.Errorf("round %d: two claims %v", round, errs)
		}

		// A takeover against a late accept through the old link's end, a
		// revoke, and a resend.
		for _, other := range []string{"accept", "revoke", "resend"} {
			row = x.reset()
			exec(t, x.pool, endLinks)
			_, hash := x.link(0)
			own := x.mustClaim(hash, "typo@example.com")
			var claimErr, otherErr error
			var accepted bool
			wg.Go(func() { _, claimErr = x.claim(hash, "ann@example.com") })
			wg.Go(func() {
				switch other {
				case "accept":
					_, accepted, otherErr = x.st.AcceptListener(ctx, row, "user_a", "ann@example.com")
				case "revoke":
					_, otherErr = x.st.RevokeListener(ctx, row)
				case "resend":
					_, otherErr = x.st.SetListenerInvitation(ctx, row, "ann@example.com", "inv_9")
				}
			})
			wg.Wait()
			if accepted {
				t.Errorf("round %d: an ended row was accepted", round)
			}
			// Either the claim took the row over (the other found it gone), or
			// the other came first and the claim was refused.
			if other != "accept" && (claimErr == nil) == (otherErr == nil) {
				t.Errorf("round %d %s: claim %v, other %v", round, other, claimErr, otherErr)
			}
			if claimErr != nil && !errors.Is(claimErr, store.ErrLinkEmail) {
				t.Errorf("round %d %s: claim %v", round, other, claimErr)
			}
			if n := x.count(`SELECT COUNT(*) FROM listeners WHERE email = 'ann@example.com'`); n != 1 {
				t.Errorf("round %d %s: %d rows", round, other, n)
			}
			if l, err := x.st.GetListener(ctx, own); err != nil || (claimErr == nil) != (l.Email == "ann@example.com") {
				t.Errorf("round %d %s: own row %+v %v", round, other, l, err)
			}
		}

		// A takeover against an admin's new link for the row.
		row = x.reset()
		exec(t, x.pool, endLinks)
		_, hash := x.link(0)
		var claimErr, linkErr error
		wg.Go(func() { _, claimErr = x.claim(hash, "ann@example.com") })
		wg.Go(func() {
			_, linkErr = x.st.CreateListenerLink(ctx, store.NewListenerLink{TokenHash: linkHash("race"), ListenerID: &row, CreatedBy: "a", TTL: time.Hour}, 50)
		})
		wg.Wait()
		// One open link for the row, whoever was first.
		if linkErr != nil || x.count(`SELECT COUNT(*) FROM listener_links WHERE listener_id IS NOT NULL AND cancelled_at IS NULL`) != 1 ||
			(claimErr != nil && !errors.Is(claimErr, store.ErrLinkEmail)) {
			t.Errorf("round %d: claim %v, link %v", round, claimErr, linkErr)
		}
	}
}
