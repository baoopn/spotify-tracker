package admin

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/baoopn/spotify-tracker/internal/domain"
	"github.com/baoopn/spotify-tracker/internal/listen"
	"github.com/baoopn/spotify-tracker/internal/logging"
	"github.com/baoopn/spotify-tracker/internal/store"
)

// ListenInfo describes listen along for the Listeners page.
type ListenInfo struct {
	// Enabled mirrors LISTEN_ENABLED.
	Enabled bool
	// AudioConfigured reports whether the S3 bucket is configured.
	AudioConfigured bool
	// URL is PUBLIC_URL + "/listen", where invitations land.
	URL string
}

// listenerAdminStore manages listener rows (implemented by *store.Store).
type listenerAdminStore interface {
	ListListeners(ctx context.Context) ([]store.Listener, error)
	GetListener(ctx context.Context, id int64) (store.Listener, error)
	CreateListener(ctx context.Context, n store.NewListener) (store.Listener, error)
	SetListenerInvitation(ctx context.Context, id int64, email, invitationID string) (store.Listener, error)
	ApproveListener(ctx context.Context, id int64, email, clerkUserID string) (store.Listener, error)
	WasRevoked(ctx context.Context, email, clerkUserID string) (bool, error)
	RevokeListener(ctx context.Context, id int64) (store.Listener, error)
	RegrantListener(ctx context.Context, id int64, g store.Regrant) (store.Listener, error)
	ListenerForUser(ctx context.Context, clerkUserID, email string) (store.Listener, error)
	ListenerHistory(ctx context.Context, listenerID int64, limit int, cursor string) ([]store.ListenPlay, *string, error)
}

// mountListeners registers the listener routes. They are writes or reveal
// email addresses, so they are never part of ReadOnlyHandler.
func (a *API) mountListeners(r chi.Router) {
	r.Get("/listeners", a.listListeners)
	r.Get("/listeners/live", a.listenersLive)
	a.mountListenRequests(r)
	a.mountListenerLinks(r)
	a.mountInviteEmail(r)
	r.Post("/listeners", a.inviteListener)
	r.Post("/listeners/{id}/resend", a.resendListener)
	r.Post("/listeners/{id}/revoke", a.revokeListener)
	r.Post("/listeners/{id}/regrant", a.regrantListener)
	r.Get("/listeners/{id}/history", a.listenerHistory)
}

// listenerHistory serves a listener's counted plays (any status), newest
// first. Read-only and not audited.
func (a *API) listenerHistory(w http.ResponseWriter, r *http.Request) {
	id, ok := listenerID(w, r)
	if !ok {
		return
	}
	limit, err := intParam(r, "limit", 50, 1, 100)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_limit", err.Error())
		return
	}
	db := a.listenerDB()
	if _, err := db.GetListener(r.Context(), id); errors.Is(err, domain.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "listener not found")
		return
	} else if err != nil {
		a.internal(w, r, err)
		return
	}
	plays, next, err := db.ListenerHistory(r.Context(), id, limit, r.URL.Query().Get("cursor"))
	if errors.Is(err, store.ErrBadCursor) {
		writeError(w, http.StatusBadRequest, "invalid_cursor", "invalid cursor")
		return
	} else if err != nil {
		a.internal(w, r, err)
		return
	}
	if plays == nil {
		plays = []store.ListenPlay{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": plays, "next_cursor": next})
}

func (a *API) listenerDB() listenerAdminStore {
	if a.listeners != nil {
		return a.listeners
	}
	return a.Store
}

func (a *API) listenerClerkAPI() listenerClerk {
	if a.clerkInv != nil {
		return a.clerkInv
	}
	return sdkListenerClerk{}
}

type listenerView struct {
	ID          int64      `json:"id"`
	Email       string     `json:"email"`
	Status      string     `json:"status"`
	ClerkUserID *string    `json:"clerk_user_id"`
	HasAccount  bool       `json:"has_account"`
	InvitedBy   string     `json:"invited_by"`
	InvitedAt   time.Time  `json:"invited_at"`
	AcceptedAt  *time.Time `json:"accepted_at"`
	RevokedAt   *time.Time `json:"revoked_at"`
	LastSeenAt  *time.Time `json:"last_seen_at"`
}

func toListenerView(l store.Listener) listenerView {
	return listenerView{ID: l.ID, Email: l.Email, Status: l.Status, ClerkUserID: l.ClerkUserID,
		HasAccount: l.ClerkUserID != nil, InvitedBy: l.InvitedBy, InvitedAt: l.InvitedAt.UTC(),
		AcceptedAt: optUTC(l.AcceptedAt), RevokedAt: optUTC(l.RevokedAt), LastSeenAt: optUTC(l.LastSeenAt)}
}

func (a *API) listListeners(w http.ResponseWriter, r *http.Request) {
	rows, err := a.listenerDB().ListListeners(r.Context())
	if err != nil {
		a.internal(w, r, err)
		return
	}
	out := make([]listenerView, len(rows))
	for i, l := range rows {
		out[i] = toListenerView(l)
	}
	pending, err := a.requestDB().PendingListenRequests(r.Context())
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "listen_enabled": a.Listen.Enabled,
		"audio_configured": a.Listen.AudioConfigured, "listen_url": a.Listen.URL, "pending_requests": pending})
}

// validEmail normalizes an email address (trimmed, lower case) and reports
// whether it is a bare address (the rule "Request an invite" uses too).
func validEmail(raw string) (string, bool) { return listen.NormalizeEmail(raw) }

// clerkFailed writes the response for a failed Clerk call.
func (a *API) clerkFailed(w http.ResponseWriter, r *http.Request, err error) {
	if msg, ok := clerkRejected(err); ok {
		a.Log.WarnContext(r.Context(), "clerk refused a listener request", logging.Err(err))
		writeError(w, http.StatusConflict, "clerk_rejected", msg)
		return
	}
	a.Log.ErrorContext(r.Context(), "clerk listener request failed", logging.Err(err))
	writeError(w, http.StatusServiceUnavailable, "clerk_unavailable", "could not reach Clerk; try again")
}

// listenerID parses {id} (a positive int64); false answers 404.
func listenerID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusNotFound, "not_found", "listener not found")
		return 0, false
	}
	return id, true
}

// Clerk cleanup results of a revoke.
const (
	cleanupOK      = "ok"
	cleanupFailed  = "failed"
	cleanupSkipped = "skipped"
)

func (a *API) revokeListener(w http.ResponseWriter, r *http.Request) {
	id, ok := listenerID(w, r)
	if !ok {
		return
	}
	// The row first: access ends here, whatever Clerk does next.
	l, err := a.listenerDB().RevokeListener(r.Context(), id)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "listener not found")
		return
	case errors.Is(err, store.ErrListenerRevoked):
		writeError(w, http.StatusConflict, "already_revoked", "this listener is already revoked")
		return
	case err != nil:
		a.internal(w, r, err)
		return
	}
	a.dropPresence(r.Context(), l.ID)
	cleanup := a.cleanupListener(r.Context(), l)
	a.audit(r, "listener.revoked", map[string]any{"id": l.ID, "email": l.Email, "clerk_cleanup": cleanup})
	writeJSON(w, http.StatusOK, map[string]any{"data": toListenerView(l), "clerk_cleanup": cleanup})
}

// cleanupListener revokes a pending invitation and removes the listener
// role from the Clerk user (never another role). Failures are logged; the
// row is revoked either way.
func (a *API) cleanupListener(ctx context.Context, l store.Listener) string {
	cl := a.listenerClerkAPI()
	result := cleanupSkipped
	fail := func(msg string, err error) {
		a.Log.WarnContext(ctx, msg, logging.Err(err))
		result = cleanupFailed
	}
	if l.ClerkInvitationID != nil && l.AcceptedAt == nil {
		result = cleanupOK
		if err := cl.RevokeInvitation(ctx, *l.ClerkInvitationID); err != nil {
			fail("revoking the listener invitation failed", err)
		}
	}
	// The Clerk user: the bound one, or (an invitee who signed up but never
	// opened /listen) the account with the invited email.
	var userID, role string
	var found bool
	var err error
	if l.ClerkUserID != nil {
		userID = *l.ClerkUserID
		role, found, err = cl.UserRole(ctx, userID)
	} else {
		userID, role, found, err = cl.FindUser(ctx, l.Email)
	}
	if l.ClerkUserID != nil || err != nil || found {
		if result == cleanupSkipped {
			result = cleanupOK
		}
	}
	switch {
	case err != nil:
		fail("reading the listener's Clerk role failed", err)
	case found && role == ListenerRole:
		if err := cl.SetRole(ctx, userID, nil); err != nil {
			fail("removing the listener role failed", err)
		}
	}
	if userID != "" && a.Redis != nil {
		_ = a.Redis.Del(ctx, ProfileCacheKey(userID)).Err()
	}
	return result
}
