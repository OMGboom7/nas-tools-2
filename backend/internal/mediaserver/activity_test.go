package mediaserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestActivityEmbyAndJellyfin(t *testing.T) {
	for _, kind := range []string{"emby", "jellyfin"} {
		t.Run(kind, func(t *testing.T) {
			path := "/proxy/System/ActivityLog/Entries"
			login := "SessionStarted"
			other := "AuthenticationSucceeded"
			if kind == "emby" {
				path = "/proxy/emby/System/ActivityLog/Entries"
				login, other = other, login
			}
			body, _ := json.Marshal(map[string]any{"Items": []map[string]string{{"Type": other}, {"Type": "LibraryScan"}, {"Type": login, "Name": "Guest", "ShortOverview": "TV", "Date": "2026-12-02T22:20:30.1234567Z"}, {"Type": "VideoPlayback", "Name": "开始", "Date": "2026-12-03T08:09:10+08:00"}, {"Type": "VideoPlaybackStopped", "Name": "结束", "Date": "unknown"}, {"Type": "VideoPlayback", "Name": "超出数量"}}})
			c, e := New(kind, "http://media.fixture/proxy", "fixture-token", transportFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != "GET" || r.URL.Path != path || strings.Contains(r.URL.String(), "fixture-token") || r.Header.Get("X-Emby-Token") != "fixture-token" {
					t.Fatal(r.URL.Path)
				}
				if (kind == "emby" && r.URL.RawQuery != "") || (kind == "jellyfin" && r.URL.Query().Get("Limit") != "3") {
					t.Fatal(r.URL.RawQuery)
				}
				return reply(200, string(body)), nil
			}))
			if e != nil {
				t.Fatal(e)
			}
			got, e := c.Activity(t.Context(), 3)
			if e != nil || len(got) != 3 || got[0] != (Activity{"LG", "Guest, TV", "2026-12-03 06:20:30"}) || got[1].Date != "2026-12-03 08:09:10" || got[2] != (Activity{"PL", "结束", "unknown"}) {
				t.Fatal(got, e)
			}
		})
	}
}
func TestActivityPlexHistoryOrdering(t *testing.T) {
	rows := []string{`{"MediaContainer":{"Metadata":[{"type":"movie","title":"A","year":"2000","lastViewedAt":50},{"type":"episode","title":"B","grandparentTitle":"Show","parentIndex":1,"index":"2","lastViewedAt":"100"},{"type":"movie","title":"Unplayed"}]}}`,
		`<MediaContainer><Video type="movie" title="A" year="2000" lastViewedAt="50"/><Video type="episode" title="B" grandparentTitle="Show" parentIndex="1" index="2" lastViewedAt="100"/><Video type="movie" title="Unplayed"/></MediaContainer>`}
	for _, body := range rows {
		c, _ := New("plex", "http://p.fixture/prefix", "private", transportFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/prefix/library/all" || r.Header.Get("X-Plex-Token") != "private" || r.URL.Query().Get("sort") != "lastViewedAt:desc" || r.URL.Query().Get("type") != "1,4" || r.URL.Query().Get("limit") != "30" {
				t.Fatal(r.URL.Path, r.URL.RawQuery)
			}
			return reply(200, body), nil
		}))
		got, e := c.Activity(t.Context(), 30)
		if e != nil || len(got) != 2 || got[0] != (Activity{"PL", "开始播放剧集 Show S1E2 B", time.Unix(100, 0).Local().Format(activityTimeLayout)}) || got[1].Event != "开始播放电影 A (2000)" {
			t.Fatal(got, e)
		}
	}
}
func TestActivityMalformedAndEmptyResponses(t *testing.T) {
	for _, tc := range []struct {
		kind, body string
		bad        bool
	}{{"plex", `{"MediaContainer":{"size":0}}`, false}, {"plex", `<MediaContainer size="0"/>`, false}, {"plex", `<html/>`, true}, {"emby", `{"Items":[]}`, false}, {"jellyfin", `{}`, true}} {
		c, _ := New(tc.kind, "media.fixture", "private", transportFunc(func(r *http.Request) (*http.Response, error) { return reply(200, tc.body), nil }))
		entries, e := c.Activity(t.Context(), 30)
		if tc.bad && !errors.Is(e, ErrResponse) || !tc.bad && (e != nil || entries == nil) {
			t.Fatal(tc.kind, entries, e)
		}
	}
}
