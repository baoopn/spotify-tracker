package store_test

// Integration tests against a real PostgreSQL for the admin tracks lyrics and
// audio filters (see translations_pg_test.go for STORE_TEST_DATABASE_URL).

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/baoopn/spotify-tracker/internal/store"
)

func TestPGAdminTracksLyricsFilter(t *testing.T) {
	st, pool := pgStore(t)
	ctx := context.Background()
	bare(t, pool, "none", 0) // no lyrics row: never looked up
	bare(t, pool, "pend", 0)
	exec(t, pool, `INSERT INTO lyrics (track_id, status) VALUES ('pend', 'pending')`)
	bare(t, pool, "nf", 0)
	exec(t, pool, `INSERT INTO lyrics (track_id, status) VALUES ('nf', 'not_found')`)
	bare(t, pool, "err", 0)
	exec(t, pool, `INSERT INTO lyrics (track_id, status, last_error) VALUES ('err', 'error', 'boom')`)
	seed(t, pool, "syn", time.Hour) // found with synced lyrics
	bare(t, pool, "plain", 0)
	exec(t, pool, `INSERT INTO lyrics (track_id, status, plain_lyrics, synced_lyrics) VALUES ('plain', 'found', 'một', '')`)
	bare(t, pool, "ins", 0)
	exec(t, pool, `INSERT INTO lyrics (track_id, status) VALUES ('ins', 'instrumental')`)

	cases := []struct {
		filter string
		want   []string
	}{
		{"", []string{"err", "ins", "nf", "none", "pend", "plain", "syn"}},
		{store.LyricsFilterMissing, []string{"err", "nf", "none", "pend"}},
		{store.LyricsFilterUnsynced, []string{"plain"}},
		{store.LyricsFilterFound, []string{"plain", "syn"}},
		{store.LyricsFilterInstrumental, []string{"ins"}},
	}
	for _, tc := range cases {
		rows, total, err := st.AdminTracks(ctx, "", "", tc.filter, "name", "asc", 50, 0)
		if err != nil {
			t.Fatalf("%q: %v", tc.filter, err)
		}
		got := make([]string, len(rows))
		for i, r := range rows {
			got[i] = r.Track.ID
		}
		slices.Sort(got)
		if !slices.Equal(got, tc.want) || total != int64(len(tc.want)) {
			t.Errorf("%q = %v (total %d), want %v", tc.filter, got, total, tc.want)
		}
	}

	if n, err := st.LyricsMissingCount(ctx); err != nil || n != 4 {
		t.Errorf("LyricsMissingCount = %d, %v; want 4", n, err)
	}

	rows, _, err := st.AdminTracks(ctx, "", "", "", "name", "asc", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	type state struct {
		status string
		synced bool
	}
	want := map[string]state{
		"none": {"pending", false}, "pend": {"pending", false}, "nf": {"not_found", false},
		"err": {"error", false}, "syn": {"found", true}, "plain": {"found", false}, "ins": {"instrumental", false},
	}
	for _, r := range rows {
		if got := (state{r.LyricsStatus, r.LyricsSynced}); got != want[r.Track.ID] {
			t.Errorf("%s = %+v, want %+v", r.Track.ID, got, want[r.Track.ID])
		}
	}
}

func TestPGAdminTracksAudioFilter(t *testing.T) {
	st, pool := pgStore(t)
	ctx := context.Background()
	exec(t, pool, `TRUNCATE track_audio, track_features`)
	seed(t, pool, "p_has", time.Hour)    // played, synced lyrics, file
	seed(t, pool, "p_none", 2*time.Hour) // played, synced lyrics, no file
	bare(t, pool, "p_bare", 3*time.Hour) // played, no lyrics, no file
	bare(t, pool, "u_has", 0)            // never played, file
	bare(t, pool, "u_none", 0)           // never played, no file
	exec(t, pool, `INSERT INTO track_features (track_id, status) VALUES ('p_has', 'enriched'), ('p_none', 'enriched'),
		('u_none', 'enriched'), ('p_bare', 'failed')`)
	// nocat has a file but no catalog track: it never shows.
	exec(t, pool, `INSERT INTO track_audio (track_id, ext, size_bytes) VALUES ('p_has', 'mp3', 1), ('u_has', 'flac', 2),
		('nocat', 'mp3', 3)`)
	hasFile := map[string]bool{"p_has": true, "u_has": true}

	list := func(tq store.TrackQuery) ([]string, []store.TrackRow) {
		t.Helper()
		tq.Limit = 50
		rows, total, err := st.AdminTrackList(ctx, tq)
		if err != nil {
			t.Fatalf("%+v: %v", tq, err)
		}
		got := make([]string, len(rows))
		for i, r := range rows {
			got[i] = r.Track.ID
			if r.HasAudio != hasFile[r.Track.ID] {
				t.Errorf("%+v: %s has_audio = %v", tq, r.Track.ID, r.HasAudio)
			}
		}
		if total != int64(len(rows)) {
			t.Errorf("%+v: total = %d, want %d", tq, total, len(rows))
		}
		slices.Sort(got)
		return got, rows
	}

	all := []string{"p_bare", "p_has", "p_none", "u_has", "u_none"}
	has, missing := store.AudioFilterHas, store.AudioFilterMissing
	for _, tc := range []struct {
		tq   store.TrackQuery
		want []string
	}{
		{store.TrackQuery{}, all},
		{store.TrackQuery{Audio: has}, []string{"p_has", "u_has"}},
		{store.TrackQuery{Audio: missing}, []string{"p_bare", "p_none", "u_none"}},
		{store.TrackQuery{Audio: has, Lyrics: store.LyricsFilterFound}, []string{"p_has"}},
		{store.TrackQuery{Audio: missing, Lyrics: store.LyricsFilterFound}, []string{"p_none"}},
		{store.TrackQuery{Audio: missing, Lyrics: store.LyricsFilterMissing}, []string{"p_bare", "u_none"}},
		{store.TrackQuery{Audio: has, Status: "enriched"}, []string{"p_has"}},
		{store.TrackQuery{Audio: missing, Status: "enriched"}, []string{"p_none", "u_none"}},
		{store.TrackQuery{Audio: missing, Status: "enriched", Lyrics: store.LyricsFilterMissing}, []string{"u_none"}},
		{store.TrackQuery{Audio: missing, Search: "p_bare"}, []string{"p_bare"}},
		{store.TrackQuery{Audio: has, Status: "failed"}, []string{}},
	} {
		if got, _ := list(tc.tq); !slices.Equal(got, tc.want) {
			t.Errorf("%+v = %v, want %v", tc.tq, got, tc.want)
		}
	}

	// Every track is in exactly one of the two lists.
	h, _ := list(store.TrackQuery{Audio: has})
	m, rows := list(store.TrackQuery{Audio: missing})
	both := slices.Concat(h, m)
	slices.Sort(both)
	if !slices.Equal(both, all) {
		t.Errorf("has + missing = %v, want %v", both, all)
	}

	// The played part of the missing list is the Audio files page's Missing tab.
	played := []string{}
	for _, r := range rows {
		if r.Plays > 0 {
			played = append(played, r.Track.ID)
		}
	}
	slices.Sort(played)
	miss, total, err := st.MissingAudio(ctx, "", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	tab := make([]string, len(miss))
	for i, r := range miss {
		tab[i] = r.Track.ID
	}
	slices.Sort(tab)
	if !slices.Equal(played, tab) || total != int64(len(tab)) || len(tab) != 2 {
		t.Errorf("played missing = %v, Missing tab = %v (total %d)", played, tab, total)
	}
}
