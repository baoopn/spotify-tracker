package admin

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/baoopn/spotify-tracker/internal/platform/postgres"
	"github.com/baoopn/spotify-tracker/internal/settings"
	"github.com/baoopn/spotify-tracker/internal/spotify"
	"github.com/baoopn/spotify-tracker/internal/store"
)

// The overview is served by the MCP (ReadOnlyHandler), so it must not ask
// the audio bucket, whatever plays.
func TestPGReadOnlyOverviewAsksNoStorage(t *testing.T) {
	url := os.Getenv("STORE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("STORE_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	first, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	_, err = first.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS admin_test")
	first.Close()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = "admin_test"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	log := slog.New(slog.DiscardHandler)
	if err := postgres.Migrate(ctx, pool, log); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`TRUNCATE tracks CASCADE`, `DELETE FROM current_playback`,
		`INSERT INTO tracks (id, name, duration_ms) VALUES ('` + audioID1 + `', 'Song', 200000)`,
		`INSERT INTO current_playback (track_id, is_playing, progress_ms, fetched_at) VALUES ('` + audioID1 + `', true, 1000, now())`} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	// No Redis: every Redis read fails at once, which the overview allows.
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, DialTimeout: 100 * time.Millisecond})
	t.Cleanup(func() { _ = rdb.Close() })
	check := &fakeChecker{found: map[string]string{audioID1: "mp3"}}
	st := settings.New(pool, nil)
	h := ReadOnlyHandler(&API{Deps: Deps{Store: store.New(pool), Settings: st, Redis: rdb, Log: log, AudioCheck: check,
		Spotify: spotify.NewManager(&spotify.OAuth{}, st, rdb, log), Listen: ListenInfo{Enabled: true, AudioConfigured: true}}})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/overview", nil))
	var body map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != 200 {
		t.Fatalf("overview = %d %s", rec.Code, rec.Body)
	}
	if string(body["now_playing"]) == "null" {
		t.Fatal("nothing plays: the test proves nothing")
	}
	if _, ok := body["listen_audio"]; ok || len(check.asked) != 0 {
		t.Errorf("listen_audio %v, storage asked %v", ok, check.asked)
	}
}
