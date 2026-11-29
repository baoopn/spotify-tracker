package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/baoopn/spotify-tracker/internal/store"
)

func (x *linkTest) resetLinks() {
	x.t.Helper()
	exec(x.t, x.pool, `TRUNCATE listeners, listener_links, listener_link_accounts, listener_invited_emails CASCADE`)
}

// account records an account made for a claim of email.
func (x *linkTest) account(id, email string, hash []byte) {
	x.t.Helper()
	err := x.st.RecordLinkAccount(context.Background(), hash, store.LinkAccount{ClerkUserID: id, Email: email, AccountCreatedAt: time.Unix(1700000000, 0)})
	if err != nil {
		x.t.Fatal(err)
	}
}

func (x *linkTest) invitedEver(email string) bool {
	x.t.Helper()
	return x.count(`SELECT COUNT(*) FROM listener_invited_emails WHERE email = '`+email+`'`) == 1
}

func (x *linkTest) bound(id string) bool {
	x.t.Helper()
	return x.count(`SELECT COUNT(*) FROM listener_link_accounts WHERE bound_at IS NOT NULL AND clerk_user_id = '`+id+`'`) == 1
}

// The record of a created account outlives its link and its listener row.
func TestPGRecordLinkAccount(t *testing.T) {
	x := newLinkTest(t)
	x.resetLinks()
	id, hash := x.link(0)
	row := x.mustClaim(hash, "ann@example.com")
	x.account("user_ann", "ann@example.com", hash)
	if n := x.count(`SELECT COUNT(*) FROM listener_link_accounts a, listener_links k WHERE a.link_id = k.id AND a.email = 'ann@example.com'
		AND a.account_created_at = to_timestamp(1700000000) AND a.bound_at IS NULL`); n != 1 {
		t.Error("not recorded with its link")
	}
	exec(t, x.pool, `DELETE FROM listener_links WHERE id = $1`, id)
	exec(t, x.pool, `DELETE FROM listeners WHERE id = $1`, row)
	if x.count(`SELECT COUNT(*) FROM listener_link_accounts`) != 1 {
		t.Error("the record is gone")
	}
	// Twice is an error (only logged by the caller).
	err := x.st.RecordLinkAccount(context.Background(), hash, store.LinkAccount{ClerkUserID: "user_ann", Email: "ann@example.com", AccountCreatedAt: time.Now()})
	if err == nil {
		t.Error("recorded twice")
	}
}

// "An admin invited this email" and "a listener was bound to this account"
// outlive whatever the rows say later.
func TestPGInviteRecordsAreDurable(t *testing.T) {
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
		x.resetLinks()
		row := x.invited("ann@example.com", nil, nil)
		_, hash := x.link(row)
		x.mustClaim(hash, "new@example.com")
		if x.invitedEver("new@example.com") {
			t.Errorf("%s: a claim counts as an invite", name)
		}
		x.account("user_new", "new@example.com", hash)
		if err := overwrite(row); err != nil {
			t.Fatal(err)
		}
		if !x.invitedEver("ann@example.com") || !x.invitedEver("new@example.com") || x.bound("user_new") != (name == "resend to an account") {
			t.Errorf("%s: forgotten", name)
		}
	}
	// Every way a row is bound.
	for name, bind := range map[string]func() error{
		"invite": func() error {
			_, err := x.st.CreateListener(ctx, store.NewListener{Email: "o@example.com", InvitedBy: "a", ClerkUserID: ptr("user_ann")})
			return err
		},
		"sign-in": func() error {
			_, hash := x.link(0)
			_, _, err := x.st.AcceptListener(ctx, x.mustClaim(hash, "ann@example.com"), "user_ann", "ann@example.com")
			return err
		},
		"re-grant": func() error {
			row := x.invited("ann@example.com", nil, nil)
			if _, err := x.st.RevokeListener(ctx, row); err != nil {
				return err
			}
			_, err := x.st.RegrantListener(ctx, row, store.Regrant{ClerkUserID: ptr("user_ann")})
			return err
		},
	} {
		x.resetLinks()
		x.account("user_ann", "ann@example.com", nil)
		x.account("user_other", "other@example.com", nil)
		if err := bind(); err != nil {
			t.Fatal(err)
		}
		exec(t, x.pool, `DELETE FROM listeners`)
		if !x.bound("user_ann") || x.bound("user_other") {
			t.Errorf("%s: not recorded", name)
		}
	}
}
