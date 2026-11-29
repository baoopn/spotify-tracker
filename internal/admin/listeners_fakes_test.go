package admin

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/baoopn/spotify-tracker/internal/domain"
	"github.com/baoopn/spotify-tracker/internal/store"
)

// fakeListeners is an in-memory listeners table with the store's rules.
type fakeListeners struct {
	mu      sync.Mutex
	rows    []store.Listener
	next    int64
	err     error // returned by every call when set
	touches int
	audit   fakeAuditor
	// beforeAccept runs inside AcceptListener before the update (races).
	beforeAccept  func()
	beforeRegrant func()
	acceptErr     error
	beforeSet     func()
	// history is returned by ListenerHistory, keyed by listener ID.
	history map[int64][]store.ListenPlay
}

func (f *fakeListeners) live(match func(store.Listener) bool) (int, bool) {
	for i, l := range f.rows {
		if l.Status != store.ListenerRevoked && match(l) {
			return i, true
		}
	}
	return 0, false
}

func (f *fakeListeners) ListListeners(context.Context) ([]store.Listener, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.Listener{}, f.rows...), f.err
}

func (f *fakeListeners) GetListener(_ context.Context, id int64) (store.Listener, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.get(id)
}

func (f *fakeListeners) get(id int64) (store.Listener, error) {
	if f.err != nil {
		return store.Listener{}, f.err
	}
	for _, l := range f.rows {
		if l.ID == id {
			return l, nil
		}
	}
	return store.Listener{}, domain.ErrNotFound
}

func (f *fakeListeners) CreateListener(ctx context.Context, n store.NewListener) (store.Listener, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ctx.Err() != nil {
		return store.Listener{}, ctx.Err()
	}
	if f.err != nil {
		return store.Listener{}, f.err
	}
	if _, dup := f.live(func(l store.Listener) bool {
		return l.Email == n.Email || (n.ClerkUserID != nil && l.ClerkUserID != nil && *l.ClerkUserID == *n.ClerkUserID)
	}); dup {
		return store.Listener{}, store.ErrListenerExists
	}
	f.next++
	l := store.Listener{ID: f.next, Email: n.Email, Status: store.ListenerInvited, ClerkUserID: n.ClerkUserID,
		ClerkInvitationID: n.ClerkInvitationID, InvitedBy: n.InvitedBy, InvitedAt: time.Now()}
	f.rows = append(f.rows, l)
	return l, nil
}

func (f *fakeListeners) SetListenerInvitation(_ context.Context, id int64, email, inv string) (store.Listener, error) {
	if f.beforeSet != nil {
		f.beforeSet()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, l := range f.rows {
		if l.ID == id && l.Status == store.ListenerInvited && l.Email == email {
			f.rows[i].ClerkInvitationID = &inv
			return f.rows[i], nil
		}
	}
	return store.Listener{}, domain.ErrNotFound
}

func (f *fakeListeners) RevokeListener(_ context.Context, id int64) (store.Listener, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, err := f.get(id)
	if err != nil {
		return l, err
	}
	if l.Status == store.ListenerRevoked {
		return store.Listener{}, store.ErrListenerRevoked
	}
	for i := range f.rows {
		if f.rows[i].ID == id {
			now := time.Now()
			f.rows[i].Status, f.rows[i].RevokedAt = store.ListenerRevoked, &now
			return f.rows[i], nil
		}
	}
	return store.Listener{}, domain.ErrNotFound
}

func (f *fakeListeners) ApproveListener(_ context.Context, id int64, email, userID string) (store.Listener, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, dup := f.live(func(l store.Listener) bool { return l.ID != id && l.ClerkUserID != nil && *l.ClerkUserID == userID }); dup {
		return store.Listener{}, store.ErrListenerExists
	}
	for i, l := range f.rows {
		if l.ID == id && l.Status == store.ListenerInvited && l.Email == email {
			f.rows[i].ClerkUserID, f.rows[i].ClerkInvitationID, f.rows[i].ViaLink = &userID, nil, false
			return f.rows[i], nil
		}
	}
	return store.Listener{}, domain.ErrNotFound
}

func (f *fakeListeners) WasRevoked(_ context.Context, email, userID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range f.rows {
		if l.Status == store.ListenerRevoked && (l.Email == email || userID != "" && l.ClerkUserID != nil && *l.ClerkUserID == userID) {
			return true, nil
		}
	}
	return false, f.err
}

func (f *fakeListeners) RegrantListener(_ context.Context, id int64, g store.Regrant) (store.Listener, error) {
	if f.beforeRegrant != nil {
		f.beforeRegrant()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	l, err := f.get(id)
	if err != nil {
		return l, err
	}
	if l.Status != store.ListenerRevoked {
		return store.Listener{}, store.ErrListenerNotRevoked
	}
	user := l.ClerkUserID
	if !g.Active {
		user = g.ClerkUserID
	}
	if _, dup := f.live(func(o store.Listener) bool {
		return o.Email == l.Email || (user != nil && o.ClerkUserID != nil && *o.ClerkUserID == *user)
	}); dup {
		return store.Listener{}, store.ErrListenerExists
	}
	for i := range f.rows {
		if r := &f.rows[i]; r.ID == id {
			r.RevokedAt = nil
			if r.Status = store.ListenerActive; !g.Active {
				r.Status, r.AcceptedAt, r.ClerkUserID, r.ClerkInvitationID = store.ListenerInvited, nil, g.ClerkUserID, g.ClerkInvitationID
			}
			if r.Status == store.ListenerActive && (r.ClerkUserID == nil || r.AcceptedAt == nil) {
				return store.Listener{}, errors.New("check constraint")
			}
			return *r, nil
		}
	}
	return store.Listener{}, domain.ErrNotFound
}

func (f *fakeListeners) ListenerForUser(_ context.Context, userID, email string) (store.Listener, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return store.Listener{}, f.err
	}
	email = strings.ToLower(email)
	if i, ok := f.live(func(l store.Listener) bool { return userID != "" && l.ClerkUserID != nil && *l.ClerkUserID == userID }); ok {
		return f.rows[i], nil
	}
	if i, ok := f.live(func(l store.Listener) bool {
		return email != "" && l.Email == email && (userID == "" || l.ClerkUserID == nil)
	}); ok {
		return f.rows[i], nil
	}
	return store.Listener{}, domain.ErrNotFound
}

func (f *fakeListeners) AcceptListener(_ context.Context, id int64, userID, email string) (store.Listener, bool, error) {
	if f.beforeAccept != nil {
		f.beforeAccept()
	}
	if f.acceptErr != nil {
		return store.Listener{}, false, f.acceptErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, l := range f.rows {
		if l.ID == id && l.Status == store.ListenerInvited &&
			(l.ClerkUserID == nil && l.Email == strings.ToLower(email) || l.ClerkUserID != nil && *l.ClerkUserID == userID) {
			now := time.Now()
			f.rows[i].Status, f.rows[i].ClerkUserID, f.rows[i].AcceptedAt, f.rows[i].LastSeenAt = store.ListenerActive, &userID, &now, &now
			return f.rows[i], true, nil
		}
	}
	l, err := f.get(id)
	return l, false, err
}

func (f *fakeListeners) TouchListener(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.touches++
	for i := range f.rows {
		if f.rows[i].ID == id {
			now := time.Now()
			f.rows[i].LastSeenAt = &now
		}
	}
	return nil
}

func (f *fakeListeners) Audit(ctx context.Context, actor, action string, detail any, ip string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.audit.Audit(ctx, actor, action, detail, ip)
}

// fakeClerk records listener Clerk calls.
type fakeClerk struct {
	users     map[string]string // email → user ID
	roles     map[string]string // user ID → role
	inviteErr error
	findErr   error
	revokeErr error
	roleErr   error
	invites   []string
	revoked   []string
	setRoles  []string
	n         int
	notified  []bool // Invite's notify, per call
	noLink    bool   // Invite returns no link
	link      string // Invite returns this link
}

// inviteLink is the (secret) link of the fake's nth invitation.
func inviteLink(n int) string {
	return "https://clerk.example.com/v1/tickets/accept?ticket=secret-" + strconv.Itoa(n)
}

func (c *fakeClerk) Invite(_ context.Context, email, redirect string, notify bool) (string, string, error) {
	if c.inviteErr != nil {
		return "", "", c.inviteErr
	}
	c.n++
	c.notified = append(c.notified, notify)
	c.invites = append(c.invites, email+" "+redirect)
	link := inviteLink(c.n)
	if c.link != "" {
		link = c.link
	}
	if c.noLink {
		link = ""
	}
	return "inv_" + string(rune('0'+c.n)), link, nil
}

func (c *fakeClerk) RevokeInvitation(_ context.Context, id string) error {
	c.revoked = append(c.revoked, id)
	return c.revokeErr
}

func (c *fakeClerk) FindUser(_ context.Context, email string) (string, string, bool, error) {
	if c.findErr != nil {
		return "", "", false, c.findErr
	}
	id, ok := c.users[email]
	return id, c.roles[id], ok, nil
}

func (c *fakeClerk) UserRole(_ context.Context, id string) (string, bool, error) {
	if c.roleErr != nil {
		return "", false, c.roleErr
	}
	role, ok := c.roles[id]
	return role, ok, nil
}

func (c *fakeClerk) SetRole(_ context.Context, id string, role *string) error {
	if c.roleErr != nil {
		return c.roleErr
	}
	v := "<nil>"
	if role != nil {
		v = *role
	}
	c.setRoles = append(c.setRoles, id+"="+v)
	return nil
}

func (f *fakeListeners) ListenerHistory(_ context.Context, id int64, limit int, cursor string) ([]store.ListenPlay, *string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if cursor == "bad" {
		return nil, nil, store.ErrBadCursor
	}
	all := f.history[id]
	start := 0
	if cursor != "" {
		start, _ = strconv.Atoi(cursor)
	}
	end := min(start+limit, len(all))
	var next *string
	if end < len(all) {
		c := strconv.Itoa(end)
		next = &c
	}
	return all[start:end], next, nil
}
