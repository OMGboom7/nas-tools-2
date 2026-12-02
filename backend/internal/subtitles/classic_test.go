package subtitles

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
)

func TestClassicEventPath(t *testing.T) {
	c, err := classicConfig(map[string]any{"host": "csf.local", "api_key": "key", "local_path": "/media", "remote_path": "/first", "local_path2": "/first", "remote_path2": "D:/library", "local_path3": "/ignored", "remote_path3": nil})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		file, ext, kind, want string
		disc                  bool
		video                 int
	}{
		{"/media/Movie.2026", ".mkv", "电影", "D:/library/Movie.2026.mkv", false, 0},
		{"/media/.mkv", ".mkv", "电影", "D:/library/.mkv.mkv", false, 0},
		{"/media2/Episode.mkv", ".mkv", "剧集", "/media2/Episode.mkv", false, 1},
		{`D:\Shows\EP01`, ".ts", "动漫", "D:/Shows/EP01.ts", false, 1},
		{"/media/Disc/Custom file stem", "", "电影", "D:/library/Disc/Disc.mp4", true, 0},
	} {
		q := ClassicEvent{File: tc.file, Extension: tc.ext, MediaType: tc.kind, Bluray: tc.disc}
		p, err := q.payload(c)
		if err != nil || p != (Payload{Path: tc.want, VideoType: tc.video, Priority: 3, Bluray: tc.disc}) {
			t.Fatal(q, p, err)
		}
	}
}

func TestClassicEventReceiptsAndLRU(t *testing.T) {
	_, db := subtitleStore(t)
	settings := map[string]any{"host": "http://csf.local", "api_key": "private-key"}
	var calls atomic.Int32
	var lost atomic.Bool
	transport := roundTrip(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer private-key" || r.URL.String() != "http://csf.local/api/v1/add-job" {
			t.Error("wrong target or token")
		}
		if lost.Load() {
			return response(r, 200, ""), nil
		}
		return response(r, 200, `{"job_id":"fixture"}`), nil
	})
	event := func(id, file int) ClassicEvent {
		return ClassicEvent{ID: fmt.Sprintf("%032x", id), File: fmt.Sprintf("/lib/Movie%d", file), MediaType: "电影", Extension: ".mkv", Settings: settings}
	}
	check := func(e ClassicEvent, want string) {
		t.Helper()
		state, err := e.Deliver(t.Context(), db, transport)
		if err != nil || state != want {
			t.Fatalf("event %s: %s, %v, want %s", e.ID, state, err, want)
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			e := event(i+1, 0)
			s, err := e.Deliver(t.Context(), db, transport)
			if err != nil || s != "sent" && s != "duplicate" {
				t.Errorf("concurrent %s: %s %v", e.ID, s, err)
			}
		}(i)
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal("duplicate request")
	}
	for i := 1; i <= 127; i++ {
		check(event(100+i, i), "sent")
	}
	check(event(300, 0), "duplicate") // touch the oldest entry
	check(event(301, 128), "sent")    // evicts file 1
	check(event(101, 1), "sent")      // original occurrence stays closed
	check(event(302, 0), "duplicate")
	check(event(303, 1), "sent")
	if calls.Load() != 130 {
		t.Fatal("eviction or replay", calls.Load())
	}
	if _, err := event(303, 2).Deliver(t.Context(), db, transport); !errors.Is(err, ErrState) {
		t.Fatal("conflicting replay", err)
	}
	lost.Store(true)
	check(event(400, 400), "uncertain")
	check(event(400, 400), "uncertain")
	check(event(401, 400), "duplicate")
	changed := event(402, 402)
	changed.Settings = map[string]any{"host": "https://new.invalid", "api_key": "bogus"}
	check(changed, "inactive")
	if calls.Load() != 131 {
		t.Fatal("ambiguous or changed target retried")
	}
	changedSettings, _ := json.Marshal(changed.Settings)
	if _, err := db.Exec("UPDATE SYSTEM_DICT SET VALUE=? WHERE KEY=?", string(changedSettings), ConfigKey); err != nil {
		t.Fatal(err)
	}
	check(event(403, 403), "inactive")
	changed.ID = event(400, 400).ID
	if _, err := changed.Deliver(t.Context(), db, transport); !errors.Is(err, ErrState) {
		t.Fatal("rebound old occurrence", err)
	}
	if _, err := db.Exec("UPDATE SYSTEM_DICT SET VALUE='[]' WHERE KEY='UserInstalledPlugins'"); err != nil {
		t.Fatal(err)
	}
	check(changed, "inactive")
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM GO_CLASSIC_SUBTITLE_RECENT").Scan(&n); err != nil || n != 128 {
		t.Fatal(n, err)
	}
}
