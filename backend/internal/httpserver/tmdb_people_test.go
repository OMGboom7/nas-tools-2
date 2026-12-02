package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func TestTMDBPeopleNames(t *testing.T) {
	for _, tc := range []struct {
		aliases []string
		want    string
	}{
		{[]string{"Latin"}, ""}, {[]string{"A", "趙雲"}, "趙雲"},
		{[]string{"趙雲", "张三", "王五"}, "王五"}, {[]string{"趙雲", "張飛"}, ""},
	} {
		if got := displayPersonAlias(tc.aliases); got != tc.want {
			t.Errorf("%v: %q", tc.aliases, got)
		}
	}
}

func TestTMDBPeopleNativeAndLegacy(t *testing.T) {
	var aliases, requests atomic.Int32
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		if r.URL.Host != "tmdb.test" || r.URL.Query().Get("api_key") != "fixture" || r.URL.Query().Get("include_adult") != "true" {
			t.Errorf("unexpected provider %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/3/search/person":
			q := r.URL.Query()
			if q.Get("query") == "张 三" && q.Get("language") != "zh" || q.Get("query") == "A & B" && q.Get("language") != "en" {
				t.Error(q)
			}
			return jsonResponse(r, `{"results":[{"id":3,"name":"Chen","profile_path":"/actor.jpg"},{"id":5,"name":"Original"},{"id":3,"name":"Chen"}]}`), nil
		case "/3/person/3":
			aliases.Add(1)
			return jsonResponse(r, `{"id":3,"also_known_as":["C","陳華","陈华"]}`), nil
		case "/3/person/5":
			return jsonResponse(r, `{"id":4,"also_known_as":["错误"]}`), nil
		case "/3/movie/11/credits", "/3/tv/11/credits":
			if r.URL.Query().Get("language") != "ja" {
				t.Error("cast ignored configured language")
			}
			return jsonResponse(r, `{"id":11,"crew":[{"id":99}],"cast":[{"id":3,"name":"Chen","gender":1,"character":"Lead","cast_id":2,"order":0,"profile_path":"/actor.jpg"},{"id":3,"name":"Chen","character":"Voice"}]}`), nil
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			return jsonResponse(r, `{}`), nil
		}
	})
	mixed, token, db := nativeServicesFixture(t, "", nil, transport)
	path := filepath.Join(filepath.Dir(db), "config.yaml")
	store := config.NewStore(path)
	if err := store.Update(map[string]any{"app.tmdb_domain": "tmdb.test", "app.rmt_tmdbkey": "fixture", "app.tmdb_image_url": "https://poster.test", "media.tmdb_language": "ja", "media.tmdb_include_adult": true}); err != nil {
		t.Fatal(err)
	}
	pure, err := newHandler(config.Config{DisableLegacy: true, ApplicationConfigPath: path}, transport)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []http.Handler{mixed, pure} {
		calls := requests.Load()
		if w := nativeJSONRequest(h, "GET", "/api/v1/media/people?keyword=Chen", "", ""); w.Code != 401 {
			t.Fatal(w.Code)
		}
		if w := nativeJSONRequest(h, "POST", "/do", token, `{"cmd":"media_person","data":{}}`); w.Code != 200 || !strings.Contains(w.Body.String(), "未指定TMDBID或关键字") {
			t.Fatal(w.Body.String())
		}
		if calls != requests.Load() {
			t.Fatal("invalid query reached provider")
		}
		for _, q := range []string{"A+%26+B", "%E5%BC%A0+%E4%B8%89"} {
			before := aliases.Load()
			w := nativeJSONRequest(h, "GET", "/api/v1/media/people?keyword="+q, token, "")
			var res struct {
				Success bool
				Data    []struct {
					ID         int
					Name, Role string
				}
			}
			if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || !res.Success || len(res.Data) != 3 || res.Data[0].Name != "陈华" || res.Data[0].Role != "Chen" || res.Data[1].Name != "Original" || res.Data[2].ID != 3 || aliases.Load()-before != 1 {
				t.Fatal(w.Body.String())
			}
		}
		for _, kind := range []string{"MOV", "TV"} {
			w := nativeJSONRequest(h, "POST", "/do", token, `{"cmd":"media_person","data":{"type":"`+kind+`","tmdbid":11,"keyword":"ignored"}}`)
			var res struct {
				Code int
				Data []map[string]any
			}
			if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != 200 || res.Code != 0 || len(res.Data) != 2 {
				t.Fatal(w.Body.String())
			}
			row := res.Data[0]
			if len(row) != 12 || row["role"] != "Lead" || row["image"] != "https://poster.test/t/p/h632/actor.jpg" || row["profile"] != "https://www.themoviedb.org/person/3" || row["gender"] != float64(1) || row["credit_id"] != nil || res.Data[1]["role"] != "Voice" {
				t.Fatal(row)
			}
		}
	}
	c, err := openTMDBPeople(store, transport)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	names, err := c.aliases(context.Background(), "3", "")
	if err != nil || strings.Join(names, "/") != "C/陳華/陈华" {
		t.Fatal(names, err)
	}
	if _, err := c.aliases(context.Background(), "5", ""); err == nil {
		t.Fatal("accepted wrong person")
	}
}
