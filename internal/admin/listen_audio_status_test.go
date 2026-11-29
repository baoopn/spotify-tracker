package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/baoopn/spotify-tracker/internal/store"
)

const (
	audioID1 = "4uLU6hMCjMI75M1A2tKUQC"
	audioID2 = "0VjIjW4GlUZAMYd2vXMi3b"
	audioID3 = "7qiZfU4dY1lWllzX7mPBI3"
)

type fakeAudioRows struct {
	rows  map[string]store.TrackAudio
	asked [][]string
	err   error
}

func (f *fakeAudioRows) TrackAudioByIDs(_ context.Context, ids []string) (map[string]store.TrackAudio, error) {
	f.asked = append(f.asked, ids)
	out := map[string]store.TrackAudio{}
	for _, id := range ids {
		if r, ok := f.rows[id]; ok {
			out[id] = r
		}
	}
	return out, f.err
}

type fakeChecker struct {
	found map[string]string
	err   error
	asked []string
}

func (f *fakeChecker) Find(_ context.Context, id string) (string, bool, error) {
	f.asked = append(f.asked, id)
	ext, ok := f.found[id]
	return ext, ok, f.err
}

func newStatusHarness(info ListenInfo, rows *fakeAudioRows, check AudioChecker) *listenersHarness {
	h := newListenersHarness()
	api := &API{Deps: Deps{Log: slog.New(slog.DiscardHandler), Listen: info, AudioCheck: check},
		audioStatusStore: rows, auditor: h.audit}
	r := chi.NewRouter()
	r.Route("/admin/api", api.mountListenAudio)
	h.router = r
	return h
}

type statusBody struct {
	Data map[string]struct {
		Available bool    `json:"available"`
		Ext       *string `json:"ext"`
		SizeBytes *int64  `json:"size_bytes"`
	} `json:"data"`
	ListenEnabled   bool `json:"listen_enabled"`
	AudioConfigured bool `json:"audio_configured"`
}

func decodeStatus(t *testing.T, out map[string]json.RawMessage) statusBody {
	t.Helper()
	raw, _ := json.Marshal(out)
	var b statusBody
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	return b
}

// manyIDs builds n distinct valid track IDs, comma-separated.
func manyIDs(n int) string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("a%020dz", i)
	}
	return strings.Join(ids, ",")
}

func TestAudioStatusRoute(t *testing.T) {
	rows := &fakeAudioRows{rows: map[string]store.TrackAudio{audioID2: {TrackID: audioID2, Ext: "mp3", SizeBytes: 1234}}}
	check := &fakeChecker{found: map[string]string{audioID1: "flac"}}
	h := newStatusHarness(ListenInfo{Enabled: true, AudioConfigured: true}, rows, check)

	code, out := h.do(t, "GET", "/admin/api/listen/audio/status?ids="+audioID1+","+audioID2+","+audioID3+","+audioID2, "")
	b := decodeStatus(t, out)
	if code != 200 || !b.ListenEnabled || !b.AudioConfigured || len(b.Data) != 3 {
		t.Fatalf("status = %d %s", code, out)
	}
	// The first id (the current song) has no row: the bucket answered.
	if d := b.Data[audioID1]; !d.Available || d.Ext == nil || *d.Ext != "flac" || d.SizeBytes != nil {
		t.Errorf("first = %+v", d)
	}
	if d := b.Data[audioID2]; !d.Available || *d.Ext != "mp3" || *d.SizeBytes != 1234 {
		t.Errorf("row = %+v", d)
	}
	if d := b.Data[audioID3]; d.Available || d.Ext != nil || d.SizeBytes != nil {
		t.Errorf("missing = %+v", d)
	}
	// One query (ids deduplicated); the bucket only for the first id.
	if len(rows.asked) != 1 || len(rows.asked[0]) != 3 || len(check.asked) != 1 || check.asked[0] != audioID1 {
		t.Errorf("asked rows %v, bucket %v", rows.asked, check.asked)
	}
	if strings.Contains(string(out["data"]), "http") {
		t.Errorf("a URL leaked: %s", out["data"])
	}
	// The first id has a row: no bucket check.
	check.asked = nil
	h.do(t, "GET", "/admin/api/listen/audio/status?ids="+audioID2+","+audioID1, "")
	if len(check.asked) != 0 {
		t.Errorf("bucket asked with a row: %v", check.asked)
	}
	// A bucket error is not fatal.
	check.err = errors.New("storage answered 500")
	if code, out := h.do(t, "GET", "/admin/api/listen/audio/status?ids="+audioID3, ""); code != 200 || decodeStatus(t, out).Data[audioID3].Available {
		t.Errorf("bucket error = %d %s", code, out)
	}

	for _, q := range []string{"", "?ids=", "?ids=nope", "?ids=" + audioID1 + ",x", "?ids=" + manyIDs(51)} {
		if code, out := h.do(t, "GET", "/admin/api/listen/audio/status"+q, ""); code != 400 || errCode(t, out) != "invalid_ids" {
			t.Errorf("%q = %d %s", q, code, out)
		}
	}
	if code, _ := h.do(t, "GET", "/admin/api/listen/audio/status?ids="+manyIDs(50), ""); code != 200 {
		t.Errorf("50 ids = %d", code)
	}
	if len(h.audit.calls) != 0 {
		t.Error("status reads were audited")
	}
}

func TestAudioStatusOff(t *testing.T) {
	rows := &fakeAudioRows{rows: map[string]store.TrackAudio{audioID1: {TrackID: audioID1, Ext: "mp3"}}}
	check := &fakeChecker{found: map[string]string{audioID1: "mp3"}}
	for _, info := range []ListenInfo{{Enabled: false, AudioConfigured: true}, {Enabled: true, AudioConfigured: false}} {
		h := newStatusHarness(info, rows, check)
		code, out := h.do(t, "GET", "/admin/api/listen/audio/status?ids="+audioID1, "")
		b := decodeStatus(t, out)
		if code != 200 || b.Data[audioID1].Available || b.ListenEnabled != info.Enabled || b.AudioConfigured != info.AudioConfigured {
			t.Errorf("%+v = %d %s", info, code, out)
		}
	}
	if len(rows.asked) != 0 || len(check.asked) != 0 {
		t.Errorf("storage asked while off: %v %v", rows.asked, check.asked)
	}
}

// After a storage error the bucket is left alone for 30 s.
func TestAudioStatusBackoff(t *testing.T) {
	check := &fakeChecker{err: errors.New("storage answered 500")}
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	a := &API{Deps: Deps{Log: slog.New(slog.DiscardHandler), Listen: ListenInfo{Enabled: true, AudioConfigured: true}, AudioCheck: check},
		audioStatusStore: &fakeAudioRows{}, now: func() time.Time { return now }}
	ask := func(id string) bool {
		out, err := a.audioStatus(context.Background(), []string{id})
		if err != nil {
			t.Fatal(err)
		}
		return out[id].Available
	}
	ask(audioID1)
	check.err, check.found = nil, map[string]string{audioID1: "mp3", audioID2: "mp3"}
	now = now.Add(29 * time.Second)
	if ask(audioID1) || ask(audioID2) || len(check.asked) != 1 {
		t.Errorf("asked within 30 s: %v", check.asked)
	}
	now = now.Add(time.Second)
	if !ask(audioID1) || len(check.asked) != 2 {
		t.Errorf("not asked after 30 s: %v", check.asked)
	}
}
