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
	err = x.st.DecideLinkAccount(context.Background(), id, time.Hour, func(_ context.Context, a store.LinkAccount) (store.LinkAccountVerdict, error) {
		asked = true
		return v, verr
	})
	return asked, err
}

func (x *linkTest) resetAccounts() {
	x.t.Helper()
	exec(x.t, x.pool, `TRUNCATE listeners, listener_links, listener_link_accounts CASCADE`)
}

func (x *linkTest) state(id string) string {
	x.t.Helper()
	var s string
	err := x.pool.QueryRow(context.Background(), `SELECT CASE WHEN deleted_at IS NOT NULL THEN 'deleted' WHEN kept_reason IS NOT NULL THEN 'kept '||kept_reason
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
	exec(t, x.pool, `UPDATE listener_links SET expires_at = now() - interval '91 days'`)
	if len(x.ripen()) != 0 {
		t.Error("the pending row still has the email")
	}
	if _, _, err := x.st.PruneListenerLinks(ctx, 90*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if ids := x.ripen(); len(ids) != 1 {
		t.Errorf("after the prune = %v", ids)
	}
	// Revoked before it was accepted.
	x.resetAccounts()
	_, hash = x.link(0)
	row := x.mustClaim(hash, "ann@example.com")
	x.account("user_ann", "ann@example.com", hash)
	if _, err := x.st.RevokeListener(ctx, row); err != nil {
		t.Fatal(err)
	}
	if ids := x.ripen(); len(ids) != 1 {
		t.Errorf("revoked = %v", ids)
	}
	// Accepted: bound, so kept for good, also after a revoke.
	x.resetAccounts()
	_, hash = x.link(0)
	row = x.mustClaim(hash, "ann@example.com")
	x.account("user_ann", "ann@example.com", hash)
	if !x.accept(row, "user_ann", "ann@example.com") {
		t.Fatal("setup")
	}
	if _, err := x.st.RevokeListener(ctx, row); err != nil {
		t.Fatal(err)
	}
	if ids := x.ripen(); len(ids) != 0 || x.state("user_ann") != "kept invited" {
		t.Errorf("accepted then revoked = %v %s", ids, x.state("user_ann"))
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
			decideErr = x.st.DecideLinkAccount(ctx, "user_typo", time.Hour, func(context.Context, store.LinkAccount) (store.LinkAccountVerdict, error) {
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
