package store_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/baoopn/spotify-tracker/internal/store"
)

// account records an account made for a claim of email.
func (x *linkTest) account(id, email string, hash []byte) {
	x.t.Helper()
	err := x.st.RecordLinkAccount(context.Background(), hash, store.LinkAccount{ClerkUserID: id, Email: email, AccountCreatedAt: time.Now()})
	if err != nil {
		x.t.Fatal(err)
	}
}

// ripen marks the candidates and makes their wait pass.
func (x *linkTest) ripen() []string {
	x.t.Helper()
	ctx := context.Background()
	if err := x.st.MarkLinkAccounts(ctx); err != nil {
		x.t.Fatal(err)
	}
	exec(x.t, x.pool, `UPDATE listener_link_accounts SET candidate_since = candidate_since - interval '61 minutes'`)
	ids, err := x.st.RipeLinkAccounts(ctx, time.Hour, 100)
	if err != nil {
		x.t.Fatal(err)
	}
	return ids
}

// decide runs the decision with a verdict; asked reports that it was called.
func (x *linkTest) decide(id string, v store.LinkAccountVerdict, verr error) (asked bool, err error) {
	err = x.st.DecideLinkAccount(context.Background(), id, time.Hour, func(_ store.LinkAccount, intent store.DeleteIntent) (store.LinkAccountVerdict, error) {
		asked = true
		if v.Gone {
			if err := intent(context.Background()); err != nil {
				x.t.Error(err)
			}
		}
		return v, verr
	})
	return asked, err
}

func (x *linkTest) resetAccounts() {
	x.t.Helper()
	exec(x.t, x.pool, `TRUNCATE listeners, listener_links, listener_link_accounts, listener_invited_emails CASCADE`)
}

func (x *linkTest) state(id string) string {
	x.t.Helper()
	var s string
	err := x.pool.QueryRow(context.Background(), `SELECT CASE WHEN deleted_at IS NOT NULL THEN 'deleted' WHEN delete_started_at IS NOT NULL THEN 'deleting' WHEN kept_reason IS NOT NULL THEN 'kept '||kept_reason
		WHEN candidate_since IS NOT NULL THEN 'candidate' ELSE 'used' END FROM listener_link_accounts WHERE clerk_user_id = $1`, id).Scan(&s)
	if err != nil {
		x.t.Fatal(err)
	}
	return s
}

// left leaves an account whose claim changed to another email.
func (x *linkTest) left() (hash []byte) {
	x.t.Helper()
	x.resetAccounts()
	_, hash = x.link(0)
	x.mustClaim(hash, "typo@example.com")
	x.account("user_typo", "typo@example.com", hash)
	x.mustClaim(hash, "ann@example.com")
	return hash
}

func TestPGUnusedAccountCandidates(t *testing.T) {
	x := newLinkTest(t)
	hash := x.left()
	x.account("user_ann", "ann@example.com", hash)
	if ids := x.ripen(); len(ids) != 1 || ids[0] != "user_typo" || x.state("user_ann") != "used" {
		t.Fatalf("ripe = %v, ann %s", ids, x.state("user_ann"))
	}
	// The wait.
	exec(t, x.pool, `UPDATE listener_link_accounts SET candidate_since = now() - interval '59 minutes' WHERE clerk_user_id = 'user_typo'`)
	if asked, err := x.decide("user_typo", store.LinkAccountVerdict{Gone: true}, nil); asked || err != nil {
		t.Errorf("decided before an hour: %v %v", asked, err)
	}
	x.ripen()
	// Claimed again: no candidate, and the wait starts over afterwards.
	x.mustClaim(hash, "typo@example.com")
	if asked, _ := x.decide("user_typo", store.LinkAccountVerdict{Gone: true}, nil); asked || x.state("user_typo") != "used" {
		t.Errorf("a claimed email was decided: %s", x.state("user_typo"))
	}
	x.mustClaim(hash, "ann@example.com")
	if err := x.st.MarkLinkAccounts(context.Background()); err != nil {
		t.Fatal(err)
	}
	if asked, _ := x.decide("user_typo", store.LinkAccountVerdict{Gone: true}, nil); asked {
		t.Error("the wait did not start over")
	}
	// Errors leave it; verdicts are stored.
	x.ripen()
	boom := errors.New("clerk down")
	if asked, err := x.decide("user_typo", store.LinkAccountVerdict{}, boom); !asked || !errors.Is(err, boom) || x.state("user_typo") != "candidate" {
		t.Errorf("error: %v %v %s", asked, err, x.state("user_typo"))
	}
	if asked, err := x.decide("user_typo", store.LinkAccountVerdict{Gone: true}, nil); !asked || err != nil || x.state("user_typo") != "deleted" {
		t.Errorf("deleted: %v %v %s", asked, err, x.state("user_typo"))
	}
	if asked, _ := x.decide("user_typo", store.LinkAccountVerdict{Gone: true}, nil); asked {
		t.Error("decided twice")
	}
	if asked, _ := x.decide("user_never_recorded", store.LinkAccountVerdict{Gone: true}, nil); asked {
		t.Error("an account we did not create was decided")
	}
	x.left()
	x.ripen()
	if _, err := x.decide("user_typo", store.LinkAccountVerdict{Kept: "sessions"}, nil); err != nil || x.state("user_typo") != "kept sessions" || len(x.ripen()) != 0 {
		t.Errorf("kept: %v %s", err, x.state("user_typo"))
	}
}

// An ended link: a pending or active row still keeps the account, and the
// record outlives link and row.
func TestPGUnusedAccountEndedLink(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	x.resetAccounts()
	_, hash := x.link(0)
	x.mustClaim(hash, "ann@example.com")
	x.account("user_ann", "ann@example.com", hash)
	if len(x.ripen()) != 0 {
		t.Error("a claimed account is a candidate")
	}
	exec(t, x.pool, `UPDATE listener_links SET expires_at = now() - interval '59 minutes'`)
	if len(x.ripen()) != 0 {
		t.Error("the link ended less than an hour ago")
	}
	exec(t, x.pool, `UPDATE listener_links SET expires_at = now() - interval '61 minutes'`)
	if ids := x.ripen(); len(ids) != 1 {
		t.Errorf("an ended link = %v", ids)
	}
	// A marked candidate whose row got a link since waits for that one too.
	row := x.count(`SELECT id FROM listeners`)
	id, _ := x.link(int64(row))
	if asked, _ := x.decide("user_ann", store.LinkAccountVerdict{Gone: true}, nil); asked {
		t.Error("decided with an open link for the row")
	}
	if _, err := x.st.CancelListenerLink(ctx, id); err != nil {
		t.Fatal(err)
	}
	if asked, _ := x.decide("user_ann", store.LinkAccountVerdict{Gone: true}, nil); asked {
		t.Error("decided right after that link was cancelled")
	}
	exec(t, x.pool, `UPDATE listener_links SET cancelled_at = now() - interval '61 minutes' WHERE id = $1`, id)
	if asked, _ := x.decide("user_ann", store.LinkAccountVerdict{}, nil); !asked {
		t.Error("not decided an hour later")
	}
	// The record outlives link and row.
	exec(t, x.pool, `UPDATE listener_links SET cancelled_at = NULL, expires_at = now() - interval '91 days'`)
	if _, rows, err := x.st.PruneListenerLinks(ctx, 90*24*time.Hour); err != nil || rows != 1 {
		t.Fatal(rows, err)
	}
	if ids := x.ripen(); len(ids) != 1 {
		t.Errorf("after the prune = %v", ids)
	}
	// Revoked before it was accepted.
	x.resetAccounts()
	_, hash = x.link(0)
	revoked := x.mustClaim(hash, "ann@example.com")
	x.account("user_ann", "ann@example.com", hash)
	if _, err := x.st.RevokeListener(ctx, revoked); err != nil {
		t.Fatal(err)
	}
	exec(t, x.pool, `UPDATE listener_links SET cancelled_at = now() - interval '61 minutes'`)
	if ids := x.ripen(); len(ids) != 1 {
		t.Errorf("revoked = %v", ids)
	}
	// Accepted: bound, so kept for good, also after a revoke.
	x.resetAccounts()
	_, hash = x.link(0)
	accepted := x.mustClaim(hash, "ann@example.com")
	x.account("user_ann", "ann@example.com", hash)
	if !x.accept(accepted, "user_ann", "ann@example.com") {
		t.Fatal("setup")
	}
	if _, err := x.st.RevokeListener(ctx, accepted); err != nil {
		t.Fatal(err)
	}
	if ids := x.ripen(); len(ids) != 0 || x.state("user_ann") != "kept invited" {
		t.Errorf("accepted then revoked = %v %s", ids, x.state("user_ann"))
	}
}

// Pending rows that are more than what ended links left still block.
func TestPGUnusedAccountPendingRows(t *testing.T) {
	x := newLinkTest(t)
	for name, sql := range map[string]string{
		"bound to another account": `UPDATE listeners SET clerk_user_id = 'user_other'`,
		"invitation":               `UPDATE listeners SET clerk_invitation_id = 'inv_1'`,
		"accepted once":            `UPDATE listeners SET accepted_at = now()`,
		"not from a link":          `UPDATE listeners SET via_link = false`,
		"admin invited another":    `UPDATE listeners SET invited_email = 'x@example.com'`,
		"active":                   `UPDATE listeners SET status = 'active', clerk_user_id = 'user_other', accepted_at = now()`,
	} {
		x.resetAccounts()
		_, hash := x.link(0)
		x.mustClaim(hash, "ann@example.com")
		x.account("user_ann", "ann@example.com", hash)
		exec(t, x.pool, `UPDATE listener_links SET expires_at = now() - interval '2 hours'`)
		if len(x.ripen()) != 1 {
			t.Fatal("setup")
		}
		exec(t, x.pool, sql)
		if asked, _ := x.decide("user_ann", store.LinkAccountVerdict{Gone: true}, nil); asked || len(x.ripen()) != 0 {
			t.Errorf("%s: %s", name, x.state("user_ann"))
		}
	}
}

// A friend comes back with a new link and the same email after the account
// was deleted, or while it is: the row is taken over and a new account works.
func TestPGUnusedAccountFriendReturns(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	for _, racing := range []bool{false, true} {
		x.resetAccounts()
		_, hash := x.link(0)
		row := x.mustClaim(hash, "ann@example.com")
		x.account("user_old", "ann@example.com", hash)
		exec(t, x.pool, `UPDATE listener_links SET expires_at = now() - interval '2 hours'`)
		if len(x.ripen()) != 1 {
			t.Fatal("setup")
		}
		id, fresh := x.link(0)
		started, release := make(chan struct{}), make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			err := x.st.DecideLinkAccount(ctx, "user_old", time.Hour, func(_ store.LinkAccount, intent store.DeleteIntent) (store.LinkAccountVerdict, error) {
				if err := intent(ctx); err != nil {
					t.Error(err)
				}
				close(started)
				<-release
				return store.LinkAccountVerdict{Gone: true}, nil
			})
			if err != nil {
				t.Error(err)
			}
		})
		<-started
		if racing {
			// The claim found the old account and waits for the decision.
			wg.Go(func() {
				if _, err := x.claim(fresh, "ann@example.com", "user_old"); !errors.Is(err, store.ErrAccountGone) {
					t.Errorf("racing claim = %v", err)
				}
			})
			time.Sleep(100 * time.Millisecond)
		}
		close(release)
		wg.Wait()
		if x.state("user_old") != "deleted" {
			t.Fatalf("old account: %s", x.state("user_old"))
		}
		// The (next) try finds no account and makes one.
		x.account("user_new", "ann@example.com", fresh)
		if got := x.mustClaim(fresh, "ann@example.com"); got != row {
			t.Errorf("row %d, want %d", got, row)
		}
		if len(x.ripen()) != 0 || x.state("user_new") != "used" {
			t.Errorf("new account: %s", x.state("user_new"))
		}
		if !x.accept(row, "user_new", "ann@example.com") || x.status(id) != "used" || x.count(`SELECT COUNT(*) FROM listeners`) != 1 {
			t.Errorf("not accepted, link %s", x.status(id))
		}
	}
	// The claim first: nothing is deleted.
	x.resetAccounts()
	_, hash := x.link(0)
	x.mustClaim(hash, "ann@example.com")
	x.account("user_old", "ann@example.com", hash)
	exec(t, x.pool, `UPDATE listener_links SET expires_at = now() - interval '2 hours'`)
	x.ripen()
	_, fresh := x.link(0)
	if _, err := x.claim(fresh, "ann@example.com", "user_old"); err != nil {
		t.Fatal(err)
	}
	if asked, err := x.decide("user_old", store.LinkAccountVerdict{Gone: true}, nil); asked || err != nil || x.state("user_old") != "used" {
		t.Errorf("decided after the claim: %v %v", asked, err)
	}
}

// An admin who invites the email again keeps the account for good.
func TestPGUnusedAccountInvitedAgain(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	for name, invite := range map[string]func() error{
		"invite": func() error {
			_, err := x.st.CreateListener(ctx, store.NewListener{Email: "typo@example.com", InvitedBy: "a", ClerkInvitationID: ptr("inv")})
			return err
		},
		"invite the account": func() error {
			_, err := x.st.CreateListener(ctx, store.NewListener{Email: "other@example.com", InvitedBy: "a", ClerkUserID: ptr("user_typo")})
			return err
		},
		"re-grant": func() error {
			row := x.invited("typo@example.com", nil, nil)
			exec(t, x.pool, `UPDATE listener_link_accounts SET kept_reason = NULL`)
			exec(t, x.pool, `TRUNCATE listener_invited_emails`)
			exec(t, x.pool, `UPDATE listeners SET via_link = true WHERE id = $1`, row)
			exec(t, x.pool, `UPDATE listeners SET invited_email = NULL WHERE id = $1`, row)
			if _, err := x.st.RevokeListener(ctx, row); err != nil {
				return err
			}
			_, err := x.st.RegrantListener(ctx, row, store.Regrant{ClerkUserID: ptr("user_typo")})
			return err
		},
		"resend": func() error {
			_, hash := x.link(0)
			row := x.mustClaim(hash, "typo@example.com")
			_, err := x.st.SetListenerInvitation(ctx, row, "typo@example.com", "inv")
			return err
		},
		"resend to the account": func() error {
			_, hash := x.link(0)
			row := x.mustClaim(hash, "typo@example.com")
			_, err := x.st.ApproveListener(ctx, row, "typo@example.com", "user_typo")
			return err
		},
	} {
		x.left()
		if len(x.ripen()) != 1 {
			t.Fatal("setup")
		}
		if err := invite(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		exec(t, x.pool, `UPDATE listeners SET status = 'revoked', revoked_at = now() WHERE status = 'invited'`)
		exec(t, x.pool, `UPDATE listener_links SET cancelled_at = now() WHERE cancelled_at IS NULL`)
		if asked, _ := x.decide("user_typo", store.LinkAccountVerdict{Gone: true}, nil); asked || len(x.ripen()) != 0 || x.state("user_typo") != "kept invited" {
			t.Errorf("%s: %s", name, x.state("user_typo"))
		}
	}
	// An email an admin invited before the record existed.
	x.resetAccounts()
	_, hash := x.link(x.invited("ann@example.com", nil, nil))
	x.mustClaim(hash, "ann@example.com")
	x.account("user_ann", "ann@example.com", hash)
	exec(t, x.pool, `UPDATE listeners SET status = 'revoked', revoked_at = now()`)
	exec(t, x.pool, `UPDATE listener_links SET cancelled_at = now()`)
	if ids := x.ripen(); len(ids) != 0 || x.state("user_ann") != "kept invited" {
		t.Errorf("admin's invitee = %v %s", ids, x.state("user_ann"))
	}
}

// While the decision holds the lock nobody can start using the account, and
// whoever looked it up before the deletion starts again.
func TestPGUnusedAccountRaces(t *testing.T) {
	x := newLinkTest(t)
	ctx := context.Background()
	var revokedRow int64
	for name, use := range map[string]func(hash []byte) error{
		"invite": func([]byte) error {
			_, err := x.st.CreateListener(ctx, store.NewListener{Email: "typo@example.com", InvitedBy: "a", ClerkUserID: ptr("user_typo")})
			return err
		},
		"re-grant": func([]byte) error {
			_, err := x.st.RegrantListener(ctx, revokedRow, store.Regrant{ClerkUserID: ptr("user_typo")})
			return err
		},
		"claim": func(hash []byte) error {
			_, err := x.claim(hash, "typo@example.com", "user_typo")
			return err
		},
	} {
		// The deletion comes first: the other waits, then is told.
		hash := x.left()
		revokedRow = 0
		if err := x.pool.QueryRow(ctx, `INSERT INTO listeners (email, status, invited_by, revoked_at, via_link) VALUES ('other@example.com', 'revoked', 'a', now(), true) RETURNING id`).
			Scan(&revokedRow); err != nil {
			t.Fatal(err)
		}
		x.ripen()
		started, release := make(chan struct{}), make(chan struct{})
		var wg sync.WaitGroup
		var decideErr, useErr error
		wg.Go(func() {
			decideErr = x.st.DecideLinkAccount(ctx, "user_typo", time.Hour, func(_ store.LinkAccount, intent store.DeleteIntent) (store.LinkAccountVerdict, error) {
				if err := intent(ctx); err != nil {
					t.Error(err)
				}
				close(started)
				<-release
				return store.LinkAccountVerdict{Gone: true}, nil
			})
		})
		<-started
		used := make(chan struct{})
		wg.Go(func() { useErr = use(hash); close(used) })
		select {
		case <-used:
			t.Errorf("%s did not wait for the decision: %v", name, useErr)
		case <-time.After(150 * time.Millisecond):
		}
		close(release)
		wg.Wait()
		if decideErr != nil || !errors.Is(useErr, store.ErrAccountGone) || x.state("user_typo") != "deleted" {
			t.Errorf("%s after the deletion: %v, %v, %s", name, decideErr, useErr, x.state("user_typo"))
		}
		// The other comes first: nothing is decided.
		hash = x.left()
		if err := x.pool.QueryRow(ctx, `INSERT INTO listeners (email, status, invited_by, revoked_at, via_link) VALUES ('other@example.com', 'revoked', 'a', now(), true) RETURNING id`).
			Scan(&revokedRow); err != nil {
			t.Fatal(err)
		}
		x.ripen()
		if err := use(hash); err != nil {
			t.Fatalf("%s first: %v", name, err)
		}
		if asked, err := x.decide("user_typo", store.LinkAccountVerdict{Gone: true}, nil); asked || err != nil {
			t.Errorf("%s first: decided %v %v", name, asked, err)
		}
	}
}
