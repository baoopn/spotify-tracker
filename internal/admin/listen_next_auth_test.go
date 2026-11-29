package admin

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/clerk/clerk-sdk-go/v2"
	"github.com/redis/go-redis/v9"

	"github.com/baoopn/spotify-tracker/internal/domain"
	"github.com/baoopn/spotify-tracker/internal/httpapi"
	"github.com/baoopn/spotify-tracker/internal/listen"
	"github.com/baoopn/spotify-tracker/internal/platform/redisx"
	"github.com/baoopn/spotify-tracker/internal/store"
)

// cannedRedis answers GET from a map and counts the reads, without a server.
type cannedRedis struct {
	values map[string]string
	reads  map[string]int
}

func (c *cannedRedis) DialHook(next redis.DialHook) redis.DialHook { return next }
func (c *cannedRedis) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (c *cannedRedis) ProcessHook(redis.ProcessHook) redis.ProcessHook {
	return func(_ context.Context, cmd redis.Cmder) error {
		get, ok := cmd.(*redis.StringCmd)
		if !ok || len(cmd.Args()) != 2 {
			cmd.SetErr(redis.Nil)
			return redis.Nil
		}
		key, _ := cmd.Args()[1].(string)
		c.reads[key]++
		v, ok := c.values[key]
		if !ok {
			get.SetErr(redis.Nil)
			return redis.Nil
		}
		get.SetVal(v)
		return nil
	}
}

type countingLocator struct{ calls int }

func (l *countingLocator) Locate(_ context.Context, id string, _ time.Duration) (*listen.AudioURL, error) {
	l.calls++
	return &listen.AudioURL{URL: "https://s3.example.com/" + id + ".mp3?sig", ExpiresAt: time.Now().Add(time.Minute), ContentType: "audio/mpeg"}, nil
}

// GET /listen/audio/next runs the real listener checks on every request: a
// revoke cuts it off on the next one, with no queue read.
func TestListenNextAuthEveryRequest(t *testing.T) {
	const cur, next = "4uLU6hMCjMI75M1A2tKUQC", "1301WleyT98MSxVHPZCA6M"
	banned := false
	a, _ := newTestAuth(t, func(_ context.Context, id string) (*clerk.User, error) {
		email := "guest@example.com"
		if id == "user_admin" {
			email = "admin@example.com"
		}
		u := verifiedUser(id, email, ListenerRole)
		u.Banned = banned
		return u, nil
	})
	uid, now := "user_g", time.Now()
	ls := &fakeListeners{rows: []store.Listener{{ID: 1, Email: "guest@example.com", Status: store.ListenerActive,
		ClerkUserID: &uid, LastSeenAt: &now}}}

	up, _ := json.Marshal(domain.UpNext{FetchedAt: now, ForTrackID: cur, Items: []domain.UpNextItem{{TrackID: next, DurationMS: 1000}}})
	snap, _ := json.Marshal(map[string]any{"is_playing": true, "progress_ms": 170_000, "fetched_at": now,
		"track": map[string]any{"id": cur, "duration_ms": 200_000}})
	canned := &cannedRedis{values: map[string]string{redisx.KeyUpNext: string(up), redisx.KeyNowPlaying: string(snap)}, reads: map[string]int{}}
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	t.Cleanup(func() { _ = rdb.Close() })
	rdb.AddHook(canned)

	loc := &countingLocator{}
	tokenAuth := a.ListenerMiddleware(ls)
	// X-Subject stands in for a verified Clerk token; without it the real
	// token check runs.
	auth := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if sub := r.Header.Get("X-Subject"); sub != "" {
				a.authorizeListener(w, r, h, ls, sub, nil)
				return
			}
			tokenAuth(h).ServeHTTP(w, r)
		})
	}
	router := httpapi.NewRouter(nil, rdb, slog.New(slog.DiscardHandler), httpapi.Options{Listen: &httpapi.ListenOptions{
		Enabled: true, Auth: auth, Me: ListenerMe, Audio: loc,
		UpNext: func(ctx context.Context) *domain.UpNext { return ReadUpNext(ctx, rdb) }}})
	call := func(path, subject string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if subject != "" {
			req.Header.Set("X-Subject", subject)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s: Cache-Control = %q", path, cc)
		}
		return rec
	}
	allowed := func(who, subject string) {
		t.Helper()
		if rec := call("/api/v1/listen/audio/next", subject); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"track_id":"`+next+`"`) {
			t.Errorf("%s = %d %s", who, rec.Code, rec.Body)
		}
	}
	// refused checks /audio and /audio/next give the same answer, and that
	// neither the queue nor the storage was touched.
	refused := func(who, subject string, code int) {
		t.Helper()
		reads, calls := canned.reads[redisx.KeyUpNext], loc.calls
		plain := call("/api/v1/listen/audio", subject)
		rec := call("/api/v1/listen/audio/next", subject)
		if rec.Code != code || plain.Code != code || rec.Body.String() != plain.Body.String() {
			t.Errorf("%s = %d %s, /audio = %d %s, want %d", who, rec.Code, rec.Body, plain.Code, plain.Body, code)
		}
		if canned.reads[redisx.KeyUpNext] != reads || loc.calls != calls || strings.Contains(rec.Body.String(), next) {
			t.Errorf("%s reached the queue or the storage", who)
		}
	}

	allowed("active listener", "user_g")
	allowed("admin", "user_admin")
	refused("no token", "", 401)
	refused("not invited", "user_other", 403)
	ls.rows[0].Status, ls.rows[0].RevokedAt = store.ListenerRevoked, &now
	refused("revoked", "user_g", 403)
	ls.rows[0].Status, ls.rows[0].RevokedAt = store.ListenerActive, nil
	allowed("granted again", "user_g")
	banned = true
	refused("banned", "user_g", 403)
	banned = false
	ls.rows = nil
	refused("deleted", "user_g", 403)
}

// The MCP's read-only admin handler has no such route either.
func TestReadOnlyHandlerHasNoListenNext(t *testing.T) {
	for _, p := range []string{"/listen/audio/next", "/api/v1/listen/audio/next", "/admin/api/listen/audio/next"} {
		rec := httptest.NewRecorder()
		ReadOnlyHandler(&API{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s = %d", p, rec.Code)
		}
	}
}
