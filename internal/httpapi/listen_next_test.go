package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/baoopn/spotify-tracker/internal/domain"
	"github.com/baoopn/spotify-tracker/internal/listen"
)

const (
	nextPath    = "/api/v1/listen/audio/next"
	nextTrackID = "1301WleyT98MSxVHPZCA6M"
	thirdTrack  = "7ouMYWpwJ422jRcDASZB7P"
)

// upNextList is a fresh list for the track playing now; edit changes it.
func upNextList(edit func(*domain.UpNext)) *domain.UpNext {
	up := &domain.UpNext{FetchedAt: lyricsNow.Add(-20 * time.Second), ForTrackID: trackID, Items: []domain.UpNextItem{
		{Position: 0, TrackID: nextTrackID, Name: "Secret Song", DurationMS: 180_000, AlbumName: "Secret Album",
			Artists: []domain.UpNextName{{ID: "a", Name: "Secret Artist"}}, CoverImageURL: "https://i.example.com/secret"},
		{Position: 1, TrackID: thirdTrack, Name: "Secret Third"},
	}}
	if edit != nil {
		edit(up)
	}
	return up
}

func upNextFunc(up *domain.UpNext) func(context.Context) *domain.UpNext {
	return func(context.Context) *domain.UpNext { return up }
}

// nextBody is the exact body with no URL.
func nextBody(forTrack, reason string) string {
	if forTrack != "null" {
		forTrack = `"` + forTrack + `"`
	}
	return `{"for_track_id":` + forTrack + `,"track_id":null,"url":null,"expires_at":null,"content_type":null,"reason":"` + reason + `"}`
}

func TestListenNext(t *testing.T) {
	fresh := lyricsNow.Add(-2 * time.Second)
	// 40 s left: 158 s + 2 s since the snapshot, of 200 s.
	playing := snapshot(true, ms(158_000), fresh, trackID, 200_000)
	// left gives a snapshot with that much left, taken now.
	left := func(d time.Duration) []byte {
		return snapshot(true, ms(200_000-d.Milliseconds()), lyricsNow, trackID, 200_000)
	}
	found := `{"for_track_id":"` + trackID + `","track_id":"` + nextTrackID +
		`","url":"https://s3.example.com/n.mp3?sig","expires_at":"2026-11-24T18:10:00Z","content_type":"audio/mpeg","reason":null}`
	list := upNextList(nil)
	aged := func(d time.Duration) *domain.UpNext {
		return upNextList(func(u *domain.UpNext) { u.FetchedAt = lyricsNow.Add(-d) })
	}
	none, notYet := nextBody(trackID, "none"), nextBody(trackID, "not_yet")

	cases := []struct {
		name    string
		snap    []byte
		up      *domain.UpNext
		loc     *fakeLocator // nil: found
		storage bool
		want    string
		located bool
	}{
		{name: "found", snap: playing, up: list, storage: true, want: found, located: true},

		{name: "null snapshot", snap: []byte("null"), up: list, storage: true, want: nextBody("null", "idle")},
		{name: "stale snapshot", snap: snapshot(true, ms(158_000), lyricsNow.Add(-2*time.Minute), trackID, 200_000), up: list, storage: true, want: nextBody("null", "idle")},
		{name: "past the end", snap: snapshot(true, ms(199_000), fresh, trackID, 200_000), up: list, storage: true, want: nextBody("null", "idle")},
		{name: "unreadable snapshot", snap: []byte("{"), up: list, storage: true, want: nextBody("null", "idle")},
		{name: "idle comes before storage", snap: []byte("null"), up: list, want: nextBody("null", "idle")},

		{name: "storage unconfigured", snap: playing, up: list, want: nextBody(trackID, "storage_unconfigured")},
		{name: "storage comes before the window", snap: left(2 * time.Minute), up: list, want: nextBody(trackID, "storage_unconfigured")},

		{name: "45.000 s left", snap: left(45 * time.Second), up: list, storage: true, want: found, located: true},
		{name: "45.001 s left", snap: left(45*time.Second + time.Millisecond), up: list, storage: true, want: notYet},
		{name: "nothing left", snap: left(0), up: list, storage: true, want: found, located: true},
		{name: "start of the song", snap: left(200 * time.Second), up: list, storage: true, want: notYet},
		{name: "paused", snap: snapshot(false, ms(190_000), fresh, trackID, 200_000), up: list, storage: true, want: notYet},
		{name: "paused at the very end", snap: snapshot(false, ms(200_000), fresh, trackID, 200_000), up: list, storage: true, want: notYet},
		{name: "unknown duration", snap: snapshot(true, ms(158_000), fresh, trackID, 0), up: list, storage: true, want: notYet},
		{name: "negative duration", snap: snapshot(true, ms(158_000), fresh, trackID, -5), up: list, storage: true, want: notYet},

		{name: "no list", snap: playing, storage: true, want: none},
		{name: "empty list", snap: playing, up: upNextList(func(u *domain.UpNext) { u.Items = nil }), storage: true, want: none},
		{name: "list of another song", snap: playing, up: upNextList(func(u *domain.UpNext) { u.ForTrackID = thirdTrack }), storage: true, want: none},
		{name: "list of no song", snap: playing, up: upNextList(func(u *domain.UpNext) { u.ForTrackID = "" }), storage: true, want: none},
		{name: "list 150 s old", snap: playing, up: aged(150 * time.Second), storage: true, want: found, located: true},
		{name: "list older", snap: playing, up: aged(150*time.Second + time.Millisecond), storage: true, want: none},
		{name: "list without a time", snap: playing, up: upNextList(func(u *domain.UpNext) { u.FetchedAt = time.Time{} }), storage: true, want: none},
		{name: "list 30 s in the future", snap: playing, up: aged(-30 * time.Second), storage: true, want: found, located: true},
		{name: "list further in the future", snap: playing, up: aged(-30*time.Second - time.Millisecond), storage: true, want: none},
		{name: "only position 1", snap: playing, up: upNextList(func(u *domain.UpNext) { u.Items = u.Items[1:] }), storage: true, want: none},
		{name: "position 0 listed last", snap: playing, up: upNextList(func(u *domain.UpNext) { u.Items[0], u.Items[1] = u.Items[1], u.Items[0] }), storage: true, want: found, located: true},
		{name: "next is the current song", snap: playing, up: upNextList(func(u *domain.UpNext) { u.Items[0].TrackID = trackID }), storage: true, want: none},
		{name: "bad next id", snap: playing, up: upNextList(func(u *domain.UpNext) { u.Items[0].TrackID = "../" + nextTrackID }), storage: true, want: none},
		{name: "no next id", snap: playing, up: upNextList(func(u *domain.UpNext) { u.Items[0].TrackID = "" }), storage: true, want: none},

		{name: "no file", snap: playing, up: list, loc: &fakeLocator{}, storage: true, want: nextBody(trackID, "not_found"), located: true},
		{name: "lookup error", snap: playing, up: list, loc: &fakeLocator{err: errors.New("storage answered 500")}, storage: true, want: nextBody(trackID, "unavailable"), located: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			loc := c.loc
			if loc == nil {
				loc = &fakeLocator{url: &listen.AudioURL{URL: "https://s3.example.com/n.mp3?sig",
					ExpiresAt: lyricsNow.Add(10 * time.Minute), ContentType: "audio/mpeg"}}
			}
			o := &ListenOptions{Enabled: true, Auth: allowAll, Me: me, UpNext: upNextFunc(c.up)}
			if c.storage {
				o.Audio = loc
			}
			rec, out := get(t, listenRouter(o, c.snap), nextPath)
			if rec.Code != 200 || string(out["data"]) != c.want {
				t.Errorf("got %d %s\nwant %s", rec.Code, out["data"], c.want)
			}
			if c.located != (loc.calls == 1) || (c.located && loc.trackID != nextTrackID) {
				t.Errorf("located %d times (%q), want located %v", loc.calls, loc.trackID, c.located)
			}
			// No names, and nothing about the later positions.
			if s := rec.Body.String(); strings.Contains(s, "Secret") || strings.Contains(s, "secret") || strings.Contains(s, thirdTrack) {
				t.Errorf("body leaks the queue: %s", s)
			}
		})
	}
}

func TestListenNextNoUpNext(t *testing.T) {
	loc := &fakeLocator{}
	_, out := get(t, listenRouter(&ListenOptions{Enabled: true, Auth: allowAll, Me: me, Audio: loc},
		snapshot(true, ms(190_000), lyricsNow, trackID, 200_000)), nextPath)
	if string(out["data"]) != nextBody(trackID, "none") || loc.calls != 0 {
		t.Errorf("nil UpNext = %s", out["data"])
	}
}

// The queue is not even read outside the window or while paused.
func TestListenNextReadsQueueOnlyInWindow(t *testing.T) {
	reads := 0
	o := &ListenOptions{Enabled: true, Auth: allowAll, Me: me, Audio: &fakeLocator{},
		UpNext: func(context.Context) *domain.UpNext { reads++; return upNextList(nil) }}
	for _, snap := range [][]byte{[]byte("null"), snapshot(true, ms(1000), lyricsNow, trackID, 200_000),
		snapshot(false, ms(190_000), lyricsNow, trackID, 200_000)} {
		get(t, listenRouter(o, snap), nextPath)
	}
	if reads != 0 {
		t.Errorf("queue read %d times", reads)
	}
}

// The URL lives for the rest of this song and the next one.
func TestListenNextRemaining(t *testing.T) {
	for _, c := range []struct {
		duration int32
		want     time.Duration
	}{{180_000, 220 * time.Second}, {0, 40 * time.Second}, {-5, 40 * time.Second}} {
		loc := &fakeLocator{}
		up := upNextList(func(u *domain.UpNext) { u.Items[0].DurationMS = c.duration })
		get(t, listenRouter(&ListenOptions{Enabled: true, Auth: allowAll, Me: me, Audio: loc, UpNext: upNextFunc(up)},
			snapshot(true, ms(158_000), lyricsNow.Add(-2*time.Second), trackID, 200_000)), nextPath)
		if loc.trackID != nextTrackID || loc.remaining != c.want {
			t.Errorf("duration %d: locate(%q, %v), want %v", c.duration, loc.trackID, loc.remaining, c.want)
		}
	}
}

// Disabled, without Clerk and refused: no queue read, no lookup, no-store.
func TestListenNextRefusals(t *testing.T) {
	deny := func(code int) func(http.Handler) http.Handler {
		return func(http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { writeError(w, code, "refused", "no") })
		}
	}
	for name, c := range map[string]struct {
		enabled bool
		auth    func(http.Handler) http.Handler
		want    int
	}{
		"disabled":    {false, allowAll, 404},
		"no clerk":    {true, nil, 503},
		"no token":    {true, deny(401), 401},
		"not invited": {true, deny(403), 403},
	} {
		loc, reads := &fakeLocator{}, 0
		rec, _ := get(t, listenRouter(&ListenOptions{Enabled: c.enabled, Auth: c.auth, Me: me, Audio: loc,
			UpNext: func(context.Context) *domain.UpNext { reads++; return upNextList(nil) }},
			snapshot(true, ms(190_000), lyricsNow, trackID, 200_000)), nextPath)
		if rec.Code != c.want || loc.calls != 0 || reads != 0 || strings.Contains(rec.Body.String(), nextTrackID) {
			t.Errorf("%s = %d %s, %d lookups, %d queue reads", name, rec.Code, rec.Body, loc.calls, reads)
		}
	}
}

// Failed reads of the playback still answer 200 idle, and no URL is logged.
func TestListenNextLogsNoURL(t *testing.T) {
	var buf bytes.Buffer
	loc := &fakeLocator{url: &listen.AudioURL{URL: "https://s3.example.com/n.mp3?X-Amz-Signature=abc", ContentType: "audio/mpeg"}}
	var readErr error
	h := &Handler{log: slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})),
		opts: Options{Listen: &ListenOptions{Enabled: true, Auth: allowAll, Me: me, Audio: loc, UpNext: upNextFunc(upNextList(nil))}},
		playback: func(context.Context) ([]byte, error) {
			return snapshot(true, ms(190_000), lyricsNow, trackID, 200_000), readErr
		},
		now: func() time.Time { return lyricsNow }}
	r := chi.NewRouter()
	r.Use(accessLog(h.log))
	r.Route("/api/v1", h.mountListen)

	if _, out := get(t, r, nextPath); !strings.Contains(string(out["data"]), "X-Amz-Signature") {
		t.Fatalf("no url: %s", out["data"])
	}
	loc.err = errors.New("storage answered 500")
	get(t, r, nextPath)
	readErr = errors.New("db down")
	if rec, out := get(t, r, nextPath); rec.Code != 200 || string(out["data"]) != nextBody("null", "idle") {
		t.Errorf("failed read = %d %s", rec.Code, out["data"])
	}
	if s := buf.String(); strings.Contains(s, "X-Amz") || strings.Contains(s, "s3.example.com") || !strings.Contains(s, "storage answered 500") {
		t.Errorf("log = %s", s)
	}
}

// No public v1 route and no MCP route serves listen along, at any path.
func TestListenNextNotInV1Routes(t *testing.T) {
	r := chi.NewRouter()
	h := &Handler{log: slog.New(slog.DiscardHandler), opts: Options{Listen: &ListenOptions{Enabled: true, Auth: allowAll, Me: me}}}
	r.Route("/api/v1", h.v1Routes)
	if err := chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if strings.Contains(route, "listen/") {
			t.Errorf("public route %s %s", method, route)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.V1Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, nextPath, nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("V1Handler = %d", rec.Code)
	}
}

func TestListenNextBodyShape(t *testing.T) {
	b, _ := json.Marshal(listenNextBody{})
	want := `{"for_track_id":null,"track_id":null,"url":null,"expires_at":null,"content_type":null,"reason":null}`
	if string(b) != want {
		t.Errorf("body = %s", b)
	}
}
