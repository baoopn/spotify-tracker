package admin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/clerk/clerk-sdk-go/v2"
	"github.com/clerk/clerk-sdk-go/v2/user"
	"github.com/go-chi/chi/v5"

	"github.com/baoopn/spotify-tracker/internal/domain"
	"github.com/baoopn/spotify-tracker/internal/listen"
	"github.com/baoopn/spotify-tracker/internal/store"
)

// asUser signs every request in as u.
func asUser(u User) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
		})
	}
}

type fakeLinks struct {
	rows []store.ListenerLink
	got  store.NewListenerLink
	err  error
}

func (f *fakeLinks) CreateListenerLink(_ context.Context, n store.NewListenerLink, maxOpen int) (store.ListenerLink, error) {
	f.got = n
	if f.err != nil {
		return store.ListenerLink{}, f.err
	}
	if len(f.rows) >= maxOpen {
		return store.ListenerLink{}, store.ErrTooManyLinks
	}
	l := store.ListenerLink{ID: int64(len(f.rows) + 1), ListenerID: n.ListenerID, Status: "open", CreatedBy: n.CreatedBy,
		CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(n.TTL).UTC()}
	if n.Label != "" {
		l.Label = &n.Label
	}
	f.rows = append(f.rows, l)
	return l, nil
}

func (f *fakeLinks) ListListenerLinks(context.Context) ([]store.ListenerLink, error) {
	return append([]store.ListenerLink{}, f.rows...), f.err
}

func (f *fakeLinks) CancelListenerLink(_ context.Context, id int64) (store.ListenerLink, error) {
	if id > int64(len(f.rows)) {
		return store.ListenerLink{}, domain.ErrNotFound
	}
	l := &f.rows[id-1]
	if l.Status != "open" {
		return store.ListenerLink{}, store.ErrLinkNotOpen
	}
	l.Status = "cancelled"
	return *l, nil
}

func TestCreateLink(t *testing.T) {
	h := newInviteHarness()
	code, out := h.do(t, "POST", "/admin/api/listeners/links", `{"label":"  For\r\nAnn ","listener_id":4}`)
	var url string
	_ = json.Unmarshal(out["url"], &url)
	token, ok := strings.CutPrefix(url, "https://listening.example.com/listen#invite=")
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if code != 201 || !ok || err != nil || len(raw) != 32 {
		t.Fatalf("create = %d, url ok %v, %v", code, ok, err)
	}
	g := h.links.got
	if g.Label != "For Ann" || *g.ListenerID != 4 || g.CreatedBy != "admin@example.com" || g.TTL != 7*24*time.Hour || len(g.TokenHash) != 32 {
		t.Errorf("stored = %+v", g)
	}
	var data map[string]any
	_ = json.Unmarshal(out["data"], &data)
	if len(data) != 9 {
		t.Errorf("data = %v", data)
	}
	for _, k := range []string{"id", "label", "listener_id", "email", "status", "created_by", "created_at", "expires_at", "used_at"} {
		if _, ok := data[k]; !ok {
			t.Errorf("missing %s", k)
		}
	}
	if a := h.lastAudit(); a.action != "listener.link_created" || a.actor != "admin@example.com" || a.detail["id"] != float64(1) {
		t.Errorf("audit = %+v", a)
	}
	// No body at all is a link without a label.
	if code, _ := h.do(t, "POST", "/admin/api/listeners/links", ``); code != 201 || h.links.got.Label != "" || h.links.got.ListenerID != nil {
		t.Errorf("empty body = %d %+v", code, h.links.got)
	}
	code, out = h.do(t, "GET", "/admin/api/listeners/links", ``)
	if code != 200 || strings.Contains(string(out["data"]), token) || strings.Contains(string(out["data"]), "url") {
		t.Errorf("list = %d %s", code, out["data"])
	}
	code, out = h.do(t, "POST", "/admin/api/listeners/links/1/cancel", ``)
	if code != 200 || !strings.Contains(string(out["data"]), `"status":"cancelled"`) || h.lastAudit().action != "listener.link_cancelled" {
		t.Errorf("cancel = %d %s", code, out)
	}
	for path, want := range map[string]string{"1": "not_open", "99": "not_found", "x": "not_found", "0": "not_found"} {
		if _, out := h.do(t, "POST", "/admin/api/listeners/links/"+path+"/cancel", ``); errCode(t, out) != want {
			t.Errorf("cancel %s = %s", path, out)
		}
	}
	// The token shows up only in the creation response.
	audits, _ := json.Marshal(h.audit.calls[0].detail)
	if all := string(audits) + h.logs.String() + string(out["data"]); strings.Contains(all, token) {
		t.Error("the token leaked")
	}
}

func TestCreateLinkErrors(t *testing.T) {
	h := newInviteHarness()
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{domain.ErrNotFound, 404, "not_found"}, {store.ErrListenerNotPending, 409, "not_pending"},
		{store.ErrTooManyLinks, 409, "too_many_links"}, {store.ErrListenerWasRevoked, 409, "was_revoked"}, {errors.New("db"), 500, "internal"},
	} {
		h.links.err = c.err
		if code, out := h.do(t, "POST", "/admin/api/listeners/links", `{}`); code != c.status || errCode(t, out) != c.code || out["url"] != nil {
			t.Errorf("%v = %d %s", c.err, code, out)
		}
	}
	h.links.err = nil
	if code, out := h.do(t, "POST", "/admin/api/listeners/links", `{"label":"`+strings.Repeat("é", 81)+`"}`); code != 422 || errCode(t, out) != "validation_failed" {
		t.Errorf("long label = %d", code)
	}
	if code, out := h.do(t, "POST", "/admin/api/listeners/links", `{"token":"mine"}`); code != 400 || errCode(t, out) != "invalid_request" {
		t.Errorf("unknown field = %d", code)
	}
	if len(h.links.rows) != 0 || len(h.audit.calls) != 0 {
		t.Error("a refused link was stored or audited")
	}
}

// Nothing new is reachable through the MCP (ReadOnlyHandler).
func TestReadOnlyHandlerHasNoInvites(t *testing.T) {
	routes := chi.NewRouter()
	(&API{}).mountListeners(routes)
	ro := ReadOnlyHandler(&API{})
	n := 0
	err := chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		n++
		rec := httptest.NewRecorder()
		ro.ServeHTTP(rec, httptest.NewRequest(method, strings.ReplaceAll(route, "{id}", "1"), nil))
		if rec.Code != 404 {
			t.Errorf("%s %s = %d", method, route, rec.Code)
		}
		return nil
	})
	if err != nil || n < 16 {
		t.Errorf("walked %d routes: %v", n, err)
	}
}

func newTestDirectory(t *testing.T) (*LinkDirectory, *[]*user.CreateParams) {
	a, _ := newTestAuth(t, nil)
	a.allowedUserIDs = []string{"user_boss"}
	var created []*user.CreateParams
	d := NewLinkDirectory(a)
	d.list = func(context.Context, *user.ListParams) (*clerk.UserList, error) { return &clerk.UserList{}, nil }
	d.create = func(_ context.Context, p *user.CreateParams) (*clerk.User, error) {
		created = append(created, p)
		return &clerk.User{ID: "user_new", CreatedAt: 1700000000123}, nil
	}
	return d, &created
}

func TestLinkDirectoryLookup(t *testing.T) {
	banned := verifiedUser("user_x", "ann@example.com", "")
	banned.Banned = true
	second := verifiedUser("user_s", "ann@example.com", "")
	second.EmailAddresses = append(second.EmailAddresses, &clerk.EmailAddress{EmailAddress: "Admin@Example.com"})
	for _, c := range []struct {
		name   string
		email  string
		u      *clerk.User
		refuse bool
	}{
		{"new", "ann@example.com", nil, false},
		{"plain account", "ann@example.com", verifiedUser("user_a", "ann@example.com", ""), false},
		{"listener account", "ann@example.com", verifiedUser("user_a", "ann@example.com", ListenerRole), false},
		{"allow-listed email, no account", "admin@example.com", nil, true},
		{"allow-listed second email", "ann@example.com", second, true},
		{"allow-listed user id", "ann@example.com", verifiedUser("user_boss", "ann@example.com", ""), true},
		{"admin role", "ann@example.com", verifiedUser("user_a", "ann@example.com", "admin"), true},
		{"banned", "ann@example.com", banned, true},
	} {
		d, created := newTestDirectory(t)
		d.list = func(_ context.Context, p *user.ListParams) (*clerk.UserList, error) {
			if len(p.EmailAddresses) != 1 || p.EmailAddresses[0] != c.email {
				t.Errorf("%s: asked for %v", c.name, p.EmailAddresses)
			}
			if c.u == nil {
				return &clerk.UserList{}, nil
			}
			return &clerk.UserList{Users: []*clerk.User{c.u}}, nil
		}
		got, err := d.Lookup(context.Background(), c.email)
		if err != nil || got.Refuse != c.refuse || len(*created) != 0 {
			t.Errorf("%s = %+v %v", c.name, got, err)
		}
		if got.Owned != (c.u != nil && !c.refuse) && !c.refuse {
			t.Errorf("%s: owned %v", c.name, got.Owned)
		}
		if c.u != nil && !c.refuse && (len(got.UserIDs) != 1 || got.UserIDs[0] != c.u.ID || len(got.Emails) != 1) {
			t.Errorf("%s = %+v", c.name, got)
		}
	}
	// An unverified address is no ownership, but still a reason to refuse.
	du, _ := newTestDirectory(t)
	unverified := verifiedUser("user_u", "other@example.com", "")
	unverified.EmailAddresses = append(unverified.EmailAddresses, unverifiedEmail("ann@example.com"), &clerk.EmailAddress{EmailAddress: "x@example.com"})
	du.list = func(_ context.Context, p *user.ListParams) (*clerk.UserList, error) {
		if p.Limit == nil || *p.Limit < 100 {
			t.Error("only Clerk's first page is asked for")
		}
		return &clerk.UserList{Users: []*clerk.User{unverified}}, nil
	}
	if got, err := du.Lookup(context.Background(), "ann@example.com"); err != nil || got.Owned || got.Refuse || len(got.UserIDs) != 1 || len(got.Emails) != 3 {
		t.Errorf("unverified = %+v %v", got, err)
	}
	unverified.Banned = true
	if got, _ := du.Lookup(context.Background(), "ann@example.com"); !got.Refuse {
		t.Error("a banned account with the unverified email was not refused")
	}
	// Another admin role name in this app: "admin" is still refused.
	d, _ := newTestDirectory(t)
	d.auth.adminRole = "owner"
	if !d.auth.isAdmin(User{Role: "Admin"}) || !d.auth.isAdmin(User{Role: "owner"}) || d.auth.isAdmin(User{Role: "listener"}) {
		t.Error("admin roles")
	}
	d.list = func(context.Context, *user.ListParams) (*clerk.UserList, error) { return nil, errors.New("down") }
	if _, err := d.Lookup(context.Background(), "ann@example.com"); !errors.Is(err, listen.ErrAccountsUnavailable) {
		t.Errorf("clerk down = %v", err)
	}
}

func TestLinkDirectoryCreate(t *testing.T) {
	d, created := newTestDirectory(t)
	made, err := d.Create(context.Background(), "ann@example.com")
	if err != nil || made.ClerkUserID != "user_new" || made.Email != "ann@example.com" || made.AccountCreatedAt.UnixMilli() != 1700000000123 {
		t.Fatalf("created = %+v %v", made, err)
	}
	// Only the email: no role, no metadata, no password, no sign-up rule
	// skipped.
	raw, _ := json.Marshal((*created)[0])
	var sent map[string]any
	_ = json.Unmarshal(raw, &sent)
	if len(sent) != 2 || sent["skip_password_requirement"] != true || (*(*created)[0].EmailAddresses)[0] != "ann@example.com" {
		t.Errorf("params = %s", raw)
	}
	apiErr := func(status int, code string) error {
		return &clerk.APIErrorResponse{HTTPStatusCode: status, Errors: []clerk.Error{{Code: code}}}
	}
	for _, c := range []struct{ err, want error }{
		{apiErr(422, "form_identifier_exists"), listen.ErrAccountExists},
		{apiErr(422, "form_email_address_blocked"), listen.ErrEmailNotUsable},
		{apiErr(403, "not_allowed_access"), listen.ErrEmailNotUsable},
		{&clerk.APIErrorResponse{HTTPStatusCode: 422, Errors: []clerk.Error{{Code: "form_param_format_invalid",
			Meta: json.RawMessage(`{"param_name":"email_address"}`)}}}, listen.ErrEmailNotUsable},
		// The instance, not the address: never the visitor's fault.
		{&clerk.APIErrorResponse{HTTPStatusCode: 422, Errors: []clerk.Error{{Code: "form_param_format_invalid",
			Meta: json.RawMessage(`{"param_name":"username"}`)}}}, listen.ErrAccountsUnavailable},
		{apiErr(422, "form_param_format_invalid"), listen.ErrAccountsUnavailable},
		{apiErr(422, "form_data_missing"), listen.ErrAccountsUnavailable},
		{apiErr(422, "form_password_pwned"), listen.ErrAccountsUnavailable},
		{apiErr(400, "x"), listen.ErrAccountsUnavailable},
		{apiErr(401, "x"), listen.ErrAccountsUnavailable},
		{apiErr(429, "x"), listen.ErrAccountsUnavailable},
		{apiErr(500, "x"), listen.ErrAccountsUnavailable},
		{errors.New("dial"), listen.ErrAccountsUnavailable},
	} {
		d.create = func(context.Context, *user.CreateParams) (*clerk.User, error) { return nil, c.err }
		if a, err := d.Create(context.Background(), "ann@example.com"); !errors.Is(err, c.want) || a.ClerkUserID != "" {
			t.Errorf("%v = %v", c.err, err)
		}
	}
}

func unverifiedEmail(addr string) *clerk.EmailAddress {
	return &clerk.EmailAddress{EmailAddress: addr, Verification: &clerk.Verification{Status: "unverified"}}
}

// clerkServer stands in for Clerk's Backend API, behind the real SDK.
func clerkServer(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(h)
	clerk.SetBackend(clerk.NewBackend(&clerk.BackendConfig{URL: &srv.URL, HTTPClient: srv.Client(), Key: clerk.String("test")}))
	t.Cleanup(func() {
		srv.Close()
		clerk.SetBackend(clerk.NewBackend(&clerk.BackendConfig{}))
	})
}

// FindUser binds only to an account whose address is verified, whatever
// Clerk lists first.
func TestFindUserNeedsVerifiedEmail(t *testing.T) {
	email := func(addr, status string) string {
		return `{"id":"e","email_address":"` + addr + `","verification":{"status":"` + status + `"}}`
	}
	u := func(id, role string, emails ...string) string {
		return `{"id":"` + id + `","public_metadata":{"role":"` + role + `"},"email_addresses":[` + strings.Join(emails, ",") + `]}`
	}
	squatter := u("user_x", "", email("x@example.com", "verified"), email("ann@example.com", "unverified"))
	none := u("user_n", "", `{"id":"e","email_address":"ann@example.com","verification":null}`)
	for _, c := range []struct {
		users []string
		id    string
	}{
		{nil, ""}, {[]string{squatter}, ""}, {[]string{none}, ""},
		{[]string{squatter, none, u("user_a", "listener", email("Ann@Example.com", "verified"))}, "user_a"},
	} {
		clerkServer(t, func(w http.ResponseWriter, r *http.Request) {
			body := `[` + strings.Join(c.users, ",") + `]`
			if strings.HasSuffix(r.URL.Path, "/count") {
				body = `{"total_count":1}`
			}
			_, _ = w.Write([]byte(body))
		})
		id, role, found, err := sdkListenerClerk{}.FindUser(context.Background(), "ann@example.com")
		if err != nil || id != c.id || found != (c.id != "") || (found && role != "listener") {
			t.Errorf("%v = %q %q %v %v", c.users, id, role, found, err)
		}
	}
	// A network error does not show the email (it is in the URL's query).
	url := "http://127.0.0.1:1"
	clerk.SetBackend(clerk.NewBackend(&clerk.BackendConfig{URL: &url, Key: clerk.String("test")}))
	_, _, _, err := sdkListenerClerk{}.FindUser(context.Background(), "ann@example.com")
	if err == nil || strings.Contains(err.Error(), "ann") {
		t.Errorf("network error = %v", err)
	}
	a, _ := newTestAuth(t, nil)
	if _, err := NewLinkDirectory(a).Lookup(context.Background(), "ann@example.com"); err == nil || strings.Contains(err.Error(), "ann") {
		t.Errorf("lookup network error = %v", err)
	}
}

// A sign-in the store refuses (an ended link, a revoked account under a new
// email, an email a claim just replaced) is a plain 403.
func TestListenerAcceptRefused(t *testing.T) {
	a, _ := newTestAuth(t, func(_ context.Context, id string) (*clerk.User, error) {
		return verifiedUser(id, "ann@example.com", ""), nil
	})
	ls := &fakeListeners{rows: []store.Listener{{ID: 5, Email: "ann@example.com", Status: store.ListenerInvited}}}
	// The claim lands between the lookup and the accept.
	ls.beforeAccept = func() { ls.rows[0].Email = "bob@example.com" }
	rec, l := serveListener(a, ls, "user_a", nil)
	if rec.Code != 403 || l != nil || ls.rows[0].Status != store.ListenerInvited || len(ls.audit.calls) != 0 {
		t.Errorf("accept = %d %s, row %+v", rec.Code, rec.Body, ls.rows[0])
	}
	// Their account is being deleted as unused.
	ls.rows[0].Email, ls.beforeAccept, ls.acceptErr = "ann@example.com", nil, store.ErrAccountGone
	if rec, _ := serveListener(a, ls, "user_a", nil); rec.Code != 503 {
		t.Errorf("account being deleted = %d %s", rec.Code, rec.Body)
	}
	ls.acceptErr = nil
	// Or deletes the row (a takeover).
	ls.rows[0].Email = "ann@example.com"
	ls.beforeAccept = func() { ls.rows = nil }
	if rec, _ := serveListener(a, ls, "user_a", nil); rec.Code != 403 {
		t.Errorf("deleted row = %d %s", rec.Code, rec.Body)
	}
}
