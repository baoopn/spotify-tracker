package admin

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/baoopn/spotify-tracker/internal/alerts"
	"github.com/baoopn/spotify-tracker/internal/domain"
	"github.com/baoopn/spotify-tracker/internal/logging"
	"github.com/baoopn/spotify-tracker/internal/notify"
	"github.com/baoopn/spotify-tracker/internal/settings"
	"github.com/baoopn/spotify-tracker/internal/store"
)

// How an invite email went out (email_via).
const (
	viaSMTP  = "smtp"  // our own template
	viaClerk = "clerk" // Clerk's email
	viaNone  = "none"  // no email was sent
)

const (
	// inviteSendTimeout bounds the SMTP delivery of an invite email, so the
	// Clerk fallback still fits in the request timeout.
	inviteSendTimeout = 8 * time.Second
	// undoTimeout bounds cleaning up after a failed invite, which runs even
	// when the admin's request was cancelled.
	undoTimeout = 10 * time.Second
	// finishTimeout bounds storing (and mailing) after an invitation is out.
	finishTimeout = 20 * time.Second
)

// inviteMailer sends invite emails (implemented by *notify.Notifier).
type inviteMailer interface {
	Usable(ctx context.Context) bool
	Send(ctx context.Context, to []string, e notify.Email) error
	Brand() notify.Brand
}

// inviteMail is the mailer, or nil when there is none.
func (a *API) inviteMail() inviteMailer {
	if a.mailer != nil {
		return a.mailer
	}
	if a.Notifier != nil {
		return a.Notifier
	}
	return nil
}

func (a *API) mailUsable(ctx context.Context) bool {
	m := a.inviteMail()
	return m != nil && m.Usable(ctx)
}

// mailInvite sends the invite template to email with link on the button.
// The link is never logged.
func (a *API) mailInvite(ctx context.Context, email, link string) error {
	if !notify.SafeURL(link) {
		return errors.New("the link cannot be put in an email") // never mail a button without its link
	}
	t, _, err := a.loadInviteEmail(ctx)
	if err != nil {
		return err
	}
	m := a.inviteMail()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), inviteSendTimeout)
	defer cancel()
	return m.Send(ctx, []string{email}, inviteEmail(t, email, link, m.Brand()))
}

func inviteEmail(t settings.InviteEmail, email, link string, b notify.Brand) notify.Email {
	return alerts.InviteEmail(t, email, b.Host, link)
}

// sendInvitation creates a Clerk invitation and emails it: our template when
// SMTP works, else Clerk's own email (with a fresh invitation). At most one
// invitation stays alive: a failed SMTP send may still have arrived, so the
// second is made only after the first is revoked. When that fails, the first
// is returned with viaNone, for the row to keep (Resend replaces it).
func (a *API) sendInvitation(ctx context.Context, email string) (invID, via string, err error) {
	cl := a.listenerClerkAPI()
	if a.mailUsable(ctx) {
		id, link, err := cl.Invite(ctx, email, a.Listen.URL, false)
		if err != nil {
			return "", "", err
		}
		if err = a.mailInvite(ctx, email, link); err == nil {
			return id, viaSMTP, nil
		}
		a.Log.WarnContext(ctx, "invite email not sent over SMTP; using Clerk's email", logging.Err(err))
		if err := a.revokeInvitation(ctx, id); err != nil {
			a.Log.ErrorContext(ctx, "revoking the unsent invitation failed; not sending another", logging.Err(err))
			return id, viaNone, nil
		}
	}
	id, _, err := cl.Invite(ctx, email, a.Listen.URL, true)
	if err != nil {
		return "", "", err
	}
	return id, viaClerk, nil
}

// mailExisting tells someone who already has an account: the template with a
// plain /listen link, over SMTP only.
func (a *API) mailExisting(ctx context.Context, email string) string {
	if !a.mailUsable(ctx) {
		return viaNone
	}
	if err := a.mailInvite(ctx, email, a.Listen.URL); err != nil {
		a.Log.WarnContext(ctx, "invite email to an existing account not sent", logging.Err(err))
		return viaNone
	}
	return viaSMTP
}

// revokeInvitation revokes an invitation, whatever happened to the request.
func (a *API) revokeInvitation(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), undoTimeout)
	defer cancel()
	return a.listenerClerkAPI().RevokeInvitation(ctx, id)
}

// finishing returns r on a bounded context that outlives the admin's
// connection: once an invitation is out, its row is stored too.
func finishing(r *http.Request) (*http.Request, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), finishTimeout)
	return r.WithContext(ctx), cancel
}

// dropProfile forgets the cached Clerk profile of a user whose role changed
// (nil: nobody).
func (a *API) dropProfile(ctx context.Context, userID *string) {
	if userID != nil && a.Redis != nil {
		_ = a.Redis.Del(ctx, ProfileCacheKey(*userID)).Err()
	}
}

// undoInvite revokes an unused invitation and removes a listener role this
// request set (each nil for none).
func (a *API) undoInvite(ctx context.Context, invID, roleUser *string) {
	if invID != nil {
		if err := a.revokeInvitation(ctx, *invID); err != nil {
			a.Log.WarnContext(ctx, "revoking an unused listener invitation failed", logging.Err(err))
		}
	}
	if roleUser != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), undoTimeout)
		defer cancel()
		if err := a.listenerClerkAPI().SetRole(ctx, *roleUser, nil); err != nil {
			a.Log.WarnContext(ctx, "removing an unused listener role failed", logging.Err(err))
		}
	}
}

// grantRole gives an account the listener role when it has none (an admin
// keeps theirs). It returns the user whose role was set, nil for none.
func (a *API) grantRole(ctx context.Context, userID, role string) (*string, error) {
	if role != "" {
		return nil, nil
	}
	lr := ListenerRole
	if err := a.listenerClerkAPI().SetRole(ctx, userID, &lr); err != nil {
		return nil, err
	}
	return &userID, nil
}

// invited is the outcome of an invite.
type invited struct {
	listener store.Listener
	found    bool   // an existing account: no invitation
	via      string // email_via
}

// sent reports whether an invitation went out.
func (i invited) sent() bool { return !i.found && i.via != viaNone }

func (a *API) inviteListener(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email string `json:"email"`
	}
	if err := decode(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	email, ok := validEmail(in.Email)
	if !ok {
		writeValidation(w, map[string]string{"email": "must be a valid email address"})
		return
	}
	res, ok := a.invite(w, r, email)
	if !ok {
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": toListenerView(res.listener), "invitation_sent": res.sent(),
		"email_via": res.via})
}

// listenerFree reports whether no live row has the email (or, when set, the
// Clerk user); false has written the error.
func (a *API) listenerFree(w http.ResponseWriter, r *http.Request, email string, userID *string) bool {
	db := a.listenerDB()
	_, err := db.ListenerForUser(r.Context(), "", email)
	if errors.Is(err, domain.ErrNotFound) && userID != nil {
		_, err = db.ListenerForUser(r.Context(), *userID, "")
	}
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return true
	case err != nil:
		a.internal(w, r, err)
	default:
		listenerExists(w)
	}
	return false
}

func listenerExists(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "listener_exists", "this email is already invited")
}

// inviteFailed writes the response when the row of an invite, resend or
// re-grant could not be stored.
func (a *API) inviteFailed(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrListenerExists):
		listenerExists(w)
	case errors.Is(err, store.ErrAccountGone):
		writeError(w, http.StatusServiceUnavailable, "clerk_unavailable", "their unused account was just deleted; try again")
	default:
		a.internal(w, r, err)
	}
}

// invite invites a validated email: an existing Clerk account gets the
// listener role, anyone else a Clerk invitation; then the row is created
// and audited. On failure it writes the error response and returns ok false.
// "Request an invite" uses it too.
func (a *API) invite(w http.ResponseWriter, r *http.Request, email string) (res invited, ok bool) {
	ctx := r.Context()
	db, cl := a.listenerDB(), a.listenerClerkAPI()
	if !a.listenerFree(w, r, email, nil) {
		return res, false
	}
	userID, role, found, err := cl.FindUser(ctx, email)
	if err != nil {
		a.clerkFailed(w, r, err)
		return res, false
	}
	n := store.NewListener{Email: email, InvitedBy: actorEmail(r)}
	res.found, res.via = found, viaNone
	var roleUser *string
	if found {
		// An existing account signs in at /listen; no invitation.
		if roleUser, err = a.grantRole(ctx, userID, role); err == nil {
			n.ClerkUserID = &userID
		}
	} else {
		var invID string
		if invID, res.via, err = a.sendInvitation(ctx, email); err == nil {
			n.ClerkInvitationID = &invID
		}
	}
	if err != nil {
		a.clerkFailed(w, r, err)
		return res, false
	}
	r, cancel := finishing(r)
	defer cancel()
	ctx = r.Context()
	res.listener, err = db.CreateListener(ctx, n)
	if err != nil {
		a.undoInvite(ctx, n.ClerkInvitationID, roleUser)
		a.inviteFailed(w, r, err)
		return res, false
	}
	if found {
		res.via = a.mailExisting(ctx, email)
	}
	a.audit(r, "listener.invited", map[string]any{"id": res.listener.ID, "email": res.listener.Email, "existing_account": found})
	return res, true
}

// loadListener loads the listener {id}; false has written the error.
func (a *API) loadListener(w http.ResponseWriter, r *http.Request) (store.Listener, bool) {
	id, ok := listenerID(w, r)
	if !ok {
		return store.Listener{}, false
	}
	l, err := a.listenerDB().GetListener(r.Context(), id)
	if errors.Is(err, domain.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "listener not found")
		return l, false
	} else if err != nil {
		a.internal(w, r, err)
		return l, false
	}
	return l, true
}

func (a *API) resendListener(w http.ResponseWriter, r *http.Request) {
	l, ok := a.loadListener(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if l.Status != store.ListenerInvited {
		writeError(w, http.StatusConflict, "not_pending", "this invitation is no longer pending")
		return
	}
	if l.ClerkUserID != nil {
		writeError(w, http.StatusConflict, "no_invitation",
			"This person already has an account. Ask them to sign in at /listen.")
		return
	}
	// They may have signed up since: an account gets no invitation, which could
	// overwrite what it has.
	userID, role, found, err := a.listenerClerkAPI().FindUser(ctx, l.Email)
	if err != nil {
		a.clerkFailed(w, r, err)
		return
	}
	if l.ViaLink {
		// An address from a link: a revoked person must not get in with it.
		revoked, err := a.listenerDB().WasRevoked(ctx, l.Email, userID)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		if revoked {
			writeError(w, http.StatusConflict, "was_revoked",
				"This person was revoked before. Revoke this entry and use Re-grant on the earlier one.")
			return
		}
	}
	if found {
		a.resendToAccount(w, r, l, userID, role)
		return
	}
	// Clerk has no resend: revoke the old invitation, then send a new one, so
	// only one is ever alive.
	if l.ClerkInvitationID != nil {
		if err := a.listenerClerkAPI().RevokeInvitation(ctx, *l.ClerkInvitationID); err != nil {
			a.clerkFailed(w, r, err)
			return
		}
	}
	invID, via, err := a.sendInvitation(ctx, l.Email)
	if err != nil {
		a.clerkFailed(w, r, err)
		return
	}
	r, cancel := finishing(r)
	defer cancel()
	l, err = a.listenerDB().SetListenerInvitation(r.Context(), l.ID, l.Email, invID)
	if err != nil {
		a.undoInvite(r.Context(), &invID, nil)
		a.resendFailed(w, r, err)
		return
	}
	a.audit(r, "listener.resent", map[string]any{"id": l.ID, "email": l.Email})
	writeJSON(w, http.StatusOK, map[string]any{"data": toListenerView(l), "email_via": via})
}

// resendToAccount tells someone who has an account by now: the listener role
// (when they have none) and the template with a plain link. The row is bound
// to the account, as by an invite, and no longer depends on a link.
func (a *API) resendToAccount(w http.ResponseWriter, r *http.Request, l store.Listener, userID, role string) {
	roleUser, err := a.grantRole(r.Context(), userID, role)
	if err != nil {
		a.clerkFailed(w, r, err)
		return
	}
	r, cancel := finishing(r)
	defer cancel()
	ctx := r.Context()
	old := l.ClerkInvitationID
	l, err = a.listenerDB().ApproveListener(ctx, l.ID, l.Email, userID)
	if err != nil {
		a.undoInvite(ctx, nil, roleUser)
		a.resendFailed(w, r, err)
		return
	}
	a.dropProfile(ctx, roleUser)
	if old != nil {
		if err := a.revokeInvitation(ctx, *old); err != nil {
			a.Log.WarnContext(ctx, "revoking the old listener invitation failed", logging.Err(err))
		}
	}
	via := a.mailExisting(ctx, l.Email)
	a.audit(r, "listener.resent", map[string]any{"id": l.ID, "email": l.Email})
	writeJSON(w, http.StatusOK, map[string]any{"data": toListenerView(l), "email_via": via})
}

// resendFailed writes the response of a row that changed meanwhile.
func (a *API) resendFailed(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, domain.ErrNotFound) {
		writeError(w, http.StatusConflict, "not_pending", "this invitation is no longer pending")
		return
	}
	a.inviteFailed(w, r, err)
}

// regrantListener brings a revoked listener back on the same row, the only
// way back for a revoked person. An account that was accepted before is
// active again at once, without an email; anyone else is invited again.
func (a *API) regrantListener(w http.ResponseWriter, r *http.Request) {
	l, ok := a.loadListener(w, r)
	if !ok {
		return
	}
	if l.Status != store.ListenerRevoked {
		notRevoked(w)
		return
	}
	if !a.listenerFree(w, r, l.Email, l.ClerkUserID) {
		return
	}
	ctx := r.Context()
	userID, role, found, err := a.regrantAccount(ctx, l)
	if err != nil {
		a.clerkFailed(w, r, err)
		return
	}
	g, via := store.Regrant{}, viaNone
	var roleUser *string
	if found {
		// A row that never was accepted cannot be active: its account is
		// invited again, as by an invite.
		g.Active = l.AcceptedAt != nil && l.ClerkUserID != nil && *l.ClerkUserID == userID
		g.ClerkUserID = &userID
		roleUser, err = a.grantRole(ctx, userID, role)
	} else {
		var invID string
		if invID, via, err = a.sendInvitation(ctx, l.Email); err == nil {
			g.ClerkInvitationID = &invID
		}
	}
	if err != nil {
		a.clerkFailed(w, r, err)
		return
	}
	r, cancel := finishing(r)
	defer cancel()
	ctx = r.Context()
	l, err = a.listenerDB().RegrantListener(ctx, l.ID, g)
	if err != nil {
		a.undoInvite(ctx, g.ClerkInvitationID, roleUser)
		switch {
		case errors.Is(err, store.ErrListenerNotRevoked):
			notRevoked(w)
		case errors.Is(err, domain.ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", "listener not found")
		default:
			a.inviteFailed(w, r, err)
		}
		return
	}
	a.dropProfile(ctx, roleUser)
	if found && !g.Active {
		via = a.mailExisting(ctx, l.Email)
	}
	a.audit(r, "listener.regranted", map[string]any{"id": l.ID, "email": l.Email})
	writeJSON(w, http.StatusOK, map[string]any{"data": toListenerView(l), "invitation_sent": !found && via != viaNone, "email_via": via})
}

// regrantAccount finds the account of a revoked listener: the bound one while
// Clerk still has it, else any account with the email.
func (a *API) regrantAccount(ctx context.Context, l store.Listener) (userID, role string, found bool, err error) {
	cl := a.listenerClerkAPI()
	if l.ClerkUserID != nil {
		role, found, err = cl.UserRole(ctx, *l.ClerkUserID)
		if err != nil || found {
			return *l.ClerkUserID, role, found, err
		}
	}
	return cl.FindUser(ctx, l.Email)
}

func notRevoked(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "not_revoked", "this listener is not revoked")
}
