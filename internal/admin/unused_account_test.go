package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/clerk/clerk-sdk-go/v2"

	"github.com/baoopn/spotify-tracker/internal/store"
)

const unusedCreatedMS = 1700000000000

// untouched is a Clerk user as our create call leaves it.
func untouched() map[string]any {
	none := []any{}
	return map[string]any{
		"id": "user_a", "last_sign_in_at": nil, "username": nil, "external_id": nil,
		"banned": false, "locked": false, "password_enabled": false, "two_factor_enabled": false, "totp_enabled": false, "backup_code_enabled": false,
		"public_metadata": map[string]any{}, "private_metadata": nil, "unsafe_metadata": map[string]any{},
		"phone_numbers": none, "web3_wallets": none, "passkeys": none, "external_accounts": none, "saml_accounts": none, "enterprise_accounts": none,
		"first_name": nil, "last_name": "",
		"email_addresses": []any{map[string]any{"id": "e1", "email_address": "Ann@example.com", "linked_to": none}},
		"created_at":      unusedCreatedMS,
	}
}

func unusedRecord() store.LinkAccount {
	at := time.UnixMilli(unusedCreatedMS)
	return store.LinkAccount{ClerkUserID: "user_a", Email: "ann@example.com", AccountCreatedAt: at, CreatedAt: at.Add(time.Second)}
}

// newInspector is a directory whose Clerk reads answer u, sessions and orgs.
func newInspector(t *testing.T, u map[string]any, sessions, orgs string) *LinkDirectory {
	d, _ := newTestDirectory(t)
	d.unused = unusedReads{
		user:     func(context.Context, string) (json.RawMessage, error) { return json.Marshal(u) },
		sessions: func(context.Context, string) (json.RawMessage, error) { return json.RawMessage(sessions), nil },
		orgs:     func(context.Context, string) (json.RawMessage, error) { return json.RawMessage(orgs), nil },
		remove:   func(context.Context, string) error { return errors.New("not expected") },
	}
	return d
}

const noList = `{"data":[],"total_count":0}`

func TestInspectUnusedDeletesOnlyUntouched(t *testing.T) {
	ctx := context.Background()
	keep, gone, err := newInspector(t, untouched(), noList, noList).InspectUnused(ctx, unusedRecord())
	if keep != "" || gone || err != nil {
		t.Fatalf("untouched = %q %v %v", keep, gone, err)
	}
	obj := map[string]any{"id": "x"}
	email := func(addr string, linked any) any {
		return map[string]any{"email_address": addr, "linked_to": linked}
	}
	none := []any{}
	for _, c := range []struct {
		field string
		value any
	}{
		{"id", "user_other"}, {"last_sign_in_at", 1700000001000}, {"username", "ann"}, {"external_id", "x1"},
		{"banned", true}, {"locked", true}, {"password_enabled", true}, {"two_factor_enabled", true}, {"totp_enabled", true}, {"backup_code_enabled", true},
		{"public_metadata", map[string]any{"role": "listener"}}, {"public_metadata", map[string]any{"role": "admin"}},
		{"public_metadata", map[string]any{"plan": 1}}, {"private_metadata", map[string]any{"x": 1}}, {"unsafe_metadata", map[string]any{"x": nil}},
		{"phone_numbers", []any{obj}}, {"web3_wallets", []any{obj}}, {"passkeys", []any{obj}}, {"external_accounts", []any{obj}},
		{"saml_accounts", []any{obj}}, {"enterprise_accounts", []any{obj}}, {"external_accounts", nil},
		{"first_name", "Ann"}, {"last_name", "B"},
		{"email_addresses", none}, {"email_addresses", []any{email("other@example.com", none)}},
		{"email_addresses", []any{email("ann@example.com", none), email("b@example.com", none)}},
		{"email_addresses", []any{email("ann@example.com", []any{obj})}}, {"email_addresses", []any{email("ann@example.com", nil)}},
		{"created_at", unusedCreatedMS + 2000}, {"created_at", "soon"}, {"created_at", 0},
	} {
		u := untouched()
		u[c.field] = c.value
		if keep, gone, err := newInspector(t, u, noList, noList).InspectUnused(ctx, unusedRecord()); keep != c.field || gone || err != nil {
			t.Errorf("%s=%v: %q %v %v", c.field, c.value, keep, gone, err)
		}
	}
	// A field Clerk does not send keeps the account, each of them.
	for f := range untouched() {
		u := untouched()
		delete(u, f)
		if keep, _, err := newInspector(t, u, noList, noList).InspectUnused(ctx, unusedRecord()); keep != f || err != nil {
			t.Errorf("no %s: %q %v", f, keep, err)
		}
	}
	// Recorded at another time than Clerk created it.
	rec := unusedRecord()
	rec.CreatedAt = rec.CreatedAt.Add(6 * time.Minute)
	if keep, _, _ := newInspector(t, untouched(), noList, noList).InspectUnused(ctx, rec); keep != "created_at" {
		t.Errorf("late record: %q", keep)
	}
	// An admin by user ID, or by email.
	d := newInspector(t, untouched(), noList, noList)
	d.auth.allowedUserIDs = []string{"user_a"}
	if keep, _, _ := d.InspectUnused(ctx, unusedRecord()); keep != "admin" {
		t.Errorf("allow-listed id: %q", keep)
	}
	d = newInspector(t, untouched(), noList, noList)
	d.auth.allowedEmails = []string{"ann@example.com"}
	if keep, _, _ := d.InspectUnused(ctx, unusedRecord()); keep != "admin" {
		t.Errorf("allow-listed email: %q", keep)
	}
}

func TestInspectUnusedSessionsAndOrgs(t *testing.T) {
	ctx := context.Background()
	for _, bad := range []string{`{"data":[{"id":"s"}],"total_count":1}`, `{"data":[],"total_count":3}`, `{"data":[]}`, `{"total_count":0}`, `[]`, `null`, `x`} {
		if keep, _, err := newInspector(t, untouched(), bad, noList).InspectUnused(ctx, unusedRecord()); keep != "sessions" || err != nil {
			t.Errorf("sessions %s: %q %v", bad, keep, err)
		}
		if keep, _, err := newInspector(t, untouched(), noList, bad).InspectUnused(ctx, unusedRecord()); keep != "organizations" || err != nil {
			t.Errorf("orgs %s: %q %v", bad, keep, err)
		}
	}
	d := newInspector(t, nil, noList, noList) // "null" user
	if keep, _, err := d.InspectUnused(ctx, unusedRecord()); keep != "unreadable" || err != nil {
		t.Errorf("null user: %q %v", keep, err)
	}
	fail := func(err error) func(context.Context, string) (json.RawMessage, error) {
		return func(context.Context, string) (json.RawMessage, error) { return nil, err }
	}
	status := func(s int) error { return &clerk.APIErrorResponse{HTTPStatusCode: s} }
	// Organizations are off for the instance: not readable, not a reason.
	for _, s := range []int{403, 404, 422} {
		d := newInspector(t, untouched(), noList, noList)
		d.unused.orgs = fail(status(s))
		if keep, gone, err := d.InspectUnused(ctx, unusedRecord()); keep != "" || gone || err != nil {
			t.Errorf("orgs %d: %q %v %v", s, keep, gone, err)
		}
	}
	// A failed read decides nothing.
	for _, err := range []error{status(500), status(429), status(401), errors.New("dial tcp"), context.DeadlineExceeded} {
		for name, mut := range map[string]func(*LinkDirectory){
			"user":     func(d *LinkDirectory) { d.unused.user = fail(err) },
			"sessions": func(d *LinkDirectory) { d.unused.sessions = fail(err) },
			"orgs":     func(d *LinkDirectory) { d.unused.orgs = fail(err) },
		} {
			d := newInspector(t, untouched(), noList, noList)
			mut(d)
			if keep, gone, got := d.InspectUnused(ctx, unusedRecord()); got == nil || keep != "" || gone {
				t.Errorf("%s %v: %q %v %v", name, err, keep, gone, got)
			}
		}
	}
	// Only the user being gone counts as done; 404 for its sessions does not.
	d = newInspector(t, untouched(), noList, noList)
	d.unused.sessions = fail(status(404))
	if _, gone, err := d.InspectUnused(ctx, unusedRecord()); gone || err == nil {
		t.Errorf("sessions 404: %v %v", gone, err)
	}
	d.unused.user = fail(status(404))
	if keep, gone, err := d.InspectUnused(ctx, unusedRecord()); !gone || keep != "" || err != nil {
		t.Errorf("gone: %q %v %v", keep, gone, err)
	}
}

func TestDeleteUnused(t *testing.T) {
	d := newInspector(t, untouched(), noList, noList)
	for _, c := range []struct {
		err  error
		gone bool
		fail bool
	}{{nil, false, false}, {&clerk.APIErrorResponse{HTTPStatusCode: 404}, true, false}, {&clerk.APIErrorResponse{HTTPStatusCode: 500}, false, true}} {
		d.unused.remove = func(_ context.Context, id string) error {
			if id != "user_a" {
				t.Errorf("id = %s", id)
			}
			return c.err
		}
		if gone, err := d.DeleteUnused(context.Background(), "user_a"); gone != c.gone || (err != nil) != c.fail {
			t.Errorf("%v: %v %v", c.err, gone, err)
		}
	}
}

// The real SDK behind a stand-in server: the reads ask for the right things.
func TestClerkUnusedReads(t *testing.T) {
	var asked []string
	clerkServer(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.Path+"?"+r.URL.Query().Get("user_id")+r.URL.Query().Get("status"))
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/users/user_a"):
			_ = json.NewEncoder(w).Encode(untouched())
		default:
			_, _ = w.Write([]byte(noList))
		}
	})
	a, _ := newTestAuth(t, nil)
	d := NewLinkDirectory(a)
	if keep, gone, err := d.InspectUnused(context.Background(), unusedRecord()); keep != "" || gone || err != nil {
		t.Errorf("inspect = %q %v %v", keep, gone, err)
	}
	if gone, err := d.DeleteUnused(context.Background(), "user_a"); gone || err != nil {
		t.Errorf("delete = %v %v", gone, err)
	}
	want := "GET /users/user_a?,GET /sessions?user_a,GET /users/user_a/organization_memberships?,DELETE /users/user_a?"
	if got := strings.Join(asked, ","); got != want {
		t.Errorf("asked %s", got)
	}
}
