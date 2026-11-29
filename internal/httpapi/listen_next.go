package httpapi

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/baoopn/spotify-tracker/internal/domain"
	"github.com/baoopn/spotify-tracker/internal/logging"
)

const (
	// nextWindow is how long before the end of a song its successor may be
	// asked for. It bounds how early a listener can learn the next song.
	nextWindow = 45 * time.Second
	// upNextMaxAge is how old the queue list may be, and upNextMaxSkew how
	// far in the future (clock skew between poller and API).
	upNextMaxAge  = 150 * time.Second
	upNextMaxSkew = 30 * time.Second
)

// More reasons why GET /listen/audio/next has no URL (it also uses the ones
// of /listen/audio).
const (
	listenNotYet = "not_yet"
	listenNone   = "none"
)

// listenNextBody is the audio of the song after the one playing now. Reason
// is null exactly when URL is set, and TrackID is null whenever URL is: the
// next song is never named without a playable file.
type listenNextBody struct {
	// ForTrackID is the track playing now; null only when idle.
	ForTrackID  *string    `json:"for_track_id"`
	TrackID     *string    `json:"track_id"`
	URL         *string    `json:"url"`
	ExpiresAt   *time.Time `json:"expires_at"`
	ContentType *string    `json:"content_type"`
	Reason      *string    `json:"reason"`
}

// GET /api/v1/listen/audio/next — a presigned URL for the song up next, so
// the page can load it before the song playing now ends. Only while playing,
// in the last nextWindow of the song. Always 200 past auth. The URL is never
// logged.
func (h *Handler) listenAudioNext(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, itemResponse[listenNextBody]{Data: h.nextAudio(r)})
}

func (h *Handler) nextAudio(r *http.Request) listenNextBody {
	ctx := r.Context()
	np, pos, ok, err := h.currentPlayback(ctx)
	if err != nil {
		h.log.WarnContext(ctx, "listen next: reading playback failed", logging.Err(err))
	}
	if err != nil || !ok {
		reason := listenIdle
		return listenNextBody{Reason: &reason}
	}
	current := np.Track.ID
	without := func(reason string) listenNextBody {
		return listenNextBody{ForTrackID: &current, Reason: &reason}
	}
	o := h.opts.Listen
	if o.Audio == nil {
		return without(listenStorageUnconfigured)
	}
	left := time.Duration(np.Track.DurationMS-pos) * time.Millisecond
	if !np.IsPlaying || np.Track.DurationMS <= 0 || left > nextWindow {
		return without(listenNotYet)
	}
	var up *domain.UpNext
	if o.UpNext != nil {
		up = o.UpNext(ctx)
	}
	next, ok := nextUp(up, current, h.clock())
	if !ok {
		return without(listenNone)
	}
	remaining := left + time.Duration(max(0, next.DurationMS))*time.Millisecond
	u, err := o.Audio.Locate(ctx, next.TrackID, remaining)
	switch {
	case err != nil:
		h.log.WarnContext(ctx, "listen next audio lookup failed", slog.String("track_id", next.TrackID), logging.Err(err))
		return without(listenUnavailable)
	case u == nil:
		return without(listenNotFound)
	}
	exp := u.ExpiresAt.UTC()
	return listenNextBody{ForTrackID: &current, TrackID: &next.TrackID, URL: &u.URL, ExpiresAt: &exp, ContentType: &u.ContentType}
}

// nextUp returns the first item of the queue list when the list is fresh and
// was read while current played.
func nextUp(up *domain.UpNext, current string, now time.Time) (domain.UpNextItem, bool) {
	if up == nil || up.ForTrackID != current {
		return domain.UpNextItem{}, false
	}
	if age := now.Sub(up.FetchedAt); age > upNextMaxAge || age < -upNextMaxSkew {
		return domain.UpNextItem{}, false
	}
	for _, it := range up.Items {
		if it.Position != 0 {
			continue
		}
		if it.TrackID == current || !listenTrackID.MatchString(it.TrackID) {
			return domain.UpNextItem{}, false
		}
		return it, true
	}
	return domain.UpNextItem{}, false
}
