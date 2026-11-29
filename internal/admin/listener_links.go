package admin

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/baoopn/spotify-tracker/internal/domain"
	"github.com/baoopn/spotify-tracker/internal/listen"
	"github.com/baoopn/spotify-tracker/internal/store"
)

// linkAdminStore manages invite links (implemented by *store.Store).
type linkAdminStore interface {
	CreateListenerLink(ctx context.Context, n store.NewListenerLink, maxOpen int) (store.ListenerLink, error)
	ListListenerLinks(ctx context.Context) ([]store.ListenerLink, error)
	CancelListenerLink(ctx context.Context, id int64) (store.ListenerLink, error)
}

func (a *API) linkDB() linkAdminStore {
	if a.links != nil {
		return a.links
	}
	return a.Store
}

// mountListenerLinks registers the invite link routes (never in
// ReadOnlyHandler).
func (a *API) mountListenerLinks(r chi.Router) {
	r.Get("/listeners/links", a.listLinks)
	r.Post("/listeners/links", a.createLink)
	r.Post("/listeners/links/{id}/cancel", a.cancelLink)
}

func (a *API) listLinks(w http.ResponseWriter, r *http.Request) {
	links, err := a.linkDB().ListListenerLinks(r.Context())
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": links})
}

// createLink creates an invite link. Its URL is returned here only: the
// token is not stored, logged or audited. It is in the URL's fragment, which
// browsers never send, so it stays out of proxy logs, analytics and Referer.
func (a *API) createLink(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Label      string `json:"label"`
		ListenerID *int64 `json:"listener_id"`
	}
	if err := decodeOptional(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	label := listen.CleanText(in.Label, false)
	if utf8.RuneCountInString(label) > listen.LinkLabelMax {
		writeValidation(w, map[string]string{"label": "must be at most " + strconv.Itoa(listen.LinkLabelMax) + " characters"})
		return
	}
	token, hash, err := listen.NewLinkToken()
	if err != nil {
		a.internal(w, r, err)
		return
	}
	l, err := a.linkDB().CreateListenerLink(r.Context(), store.NewListenerLink{TokenHash: hash, Label: label,
		ListenerID: in.ListenerID, CreatedBy: actorEmail(r), TTL: listen.LinkTTL}, listen.LinkMaxOpen)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "listener not found")
		return
	case errors.Is(err, store.ErrListenerNotPending):
		writeError(w, http.StatusConflict, "not_pending", "this invitation is no longer pending")
		return
	case errors.Is(err, store.ErrListenerWasRevoked):
		writeError(w, http.StatusConflict, "was_revoked",
			"This person was revoked before, so a link cannot let them in. Send the invitation by email, or use Re-grant.")
		return
	case errors.Is(err, store.ErrTooManyLinks):
		writeError(w, http.StatusConflict, "too_many_links",
			"at most "+strconv.Itoa(listen.LinkMaxOpen)+" links can be open; cancel some first")
		return
	case err != nil:
		a.internal(w, r, err)
		return
	}
	a.audit(r, "listener.link_created", linkDetail(l))
	writeJSON(w, http.StatusCreated, map[string]any{"data": l, "url": a.Listen.URL + "#invite=" + token})
}

func linkDetail(l store.ListenerLink) map[string]any {
	return map[string]any{"id": l.ID, "label": l.Label, "listener_id": l.ListenerID}
}

func (a *API) cancelLink(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusNotFound, "not_found", "link not found")
		return
	}
	l, err := a.linkDB().CancelListenerLink(r.Context(), id)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "link not found")
		return
	case errors.Is(err, store.ErrLinkNotOpen):
		writeError(w, http.StatusConflict, "not_open", "this link already ended")
		return
	case err != nil:
		a.internal(w, r, err)
		return
	}
	a.audit(r, "listener.link_cancelled", linkDetail(l))
	writeJSON(w, http.StatusOK, map[string]any{"data": l})
}
