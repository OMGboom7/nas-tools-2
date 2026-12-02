package httpserver

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/recognitioncache"
)

func TestClassicMediaInfo(t *testing.T) {
	dir := t.TempDir()
	var calls, searches atomic.Int32
	series := `{"id":21,"name":"星海","first_air_date":"2022-02-03","vote_average":8.25,"overview":"一部剧","poster_path":"/p.jpg","seasons":[{"season_number":0},{"season_number":2},{"season_number":1}]}`
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		switch r.URL.Path {
		case "/3/search/tv":
			searches.Add(1)
			if r.URL.Query().Get("query") == "断线" {
				return nil, errors.New("fixture offline")
			}
			if r.URL.Query().Get("query") != "星海" {
				return jsonResponse(r, `{"results":[]}`), nil
			}
			return jsonResponse(r, `{"results":[{"id":21,"name":"星海","first_air_date":"2022-02-03"}]}`), nil
		case "/3/tv/21":
			return jsonResponse(r, series), nil
		case "/3/movie/7":
			return jsonResponse(r, `{"id":7,"title":"影片","release_date":"2020-02-03","overview":"简介","vote_average":7.61}`), nil
		case "/3/movie/8":
			return jsonResponse(r, `{"id":99,"title":"串号"}`), nil
		case "/v3/movies/7":
			return jsonResponse(r, `{"tmdb_id":7,"movieposter":[{"url":"https://assets.fanart.tv/fanart/movie.jpg"}]}`), nil
		case "/api/v2/tv/17":
			return jsonResponse(r, `{"id":"17","type":"tv","title":"星海","year":"2022"}`), nil
		case "/v0/subjects/18":
			return jsonResponse(r, `{"id":18,"name":"星海","date":"2022-02-03"}`), nil
		default:
			t.Errorf("unexpected upstream %s", r.URL.Path)
			return jsonResponse(r, `{}`), nil
		}
	})
	mixed, _, _ := nativeSiteFixtureAt(t, dir, transport)
	path := filepath.Join(dir, "config.yaml")
	dbPath := filepath.Join(dir, "user.db")
	configureTMDBSeasonTest(t, dbPath)
	pure, err := newHandler(config.Config{ApplicationConfigPath: path, DisableLegacy: true}, transport)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO RSS_TVS (ID,NAME,YEAR,TMDBID,DESC,NOTE) VALUES (51,'星海','2022','DB:17','已存简介','{"poster":"saved.jpg","vote":"9.2","release_date":"2022-02-03"}'), (52,'星海','2022','21','','{}');
 INSERT INTO RSS_MOVIES(ID,NAME,TMDBID) VALUES(71,'影片','99');`)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []http.Handler{mixed, pure} {
		tok := loginForTest(t, h, "admin", "password")
		call := func(form url.Values) (int, map[string]any) {
			t.Helper()
			req := httptest.NewRequest("POST", "/api/v1/media/info", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Authorization", tok)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			var out map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err, w.Body.String())
			}
			return w.Code, out
		}
		for _, path := range []string{"/api/v1/media/info", "/do"} {
			if w := nativeJSONRequest(h, "POST", path, "", `{"cmd":"media_info","data":{"type":"TV","rssid":"51"}}`); w.Code != 401 {
				t.Fatal(w.Code, w.Body.String())
			}
		}
		if status, _ := call(url.Values{}); status != 400 {
			t.Fatal(status)
		}
		before := calls.Load()
		_, saved := call(url.Values{"type": {"TV"}, "rssid": {"51"}, "page": {"ignored"}})
		r := objectValue(saved["data"])
		if saved["success"] != true || r["tmdbid"] != nil || r["page"] != nil || r["link_url"] != "https://movie.douban.com/subject/17" || r["rssid"] != "51" || r["vote_average"] != "9.2" || r["overview"] != "已存简介" || len(slice(r["seasons"])) != 0 {
			t.Fatal(saved)
		}
		w := nativeJSONRequest(h, "POST", "/do", tok, `{"cmd":"media_info","data":{"type":"TV","rssid":51,"id":"DB:17","page":3}}`)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"page":3`) || !strings.Contains(w.Body.String(), `"poster_path":"saved.jpg"`) {
			t.Fatal(w.Code, w.Body.String())
		}
		_, missing := call(url.Values{"type": {"TV"}, "rssid": {"999"}})
		if missing["success"] != false || missing["message"] != "无法查询到订阅信息" || calls.Load() != before {
			t.Fatal(missing, calls.Load(), before)
		}
		for _, id := range []string{"21", "DB:17", "BG:18"} {
			_, response := call(url.Values{"type": {"TV"}, "id": {id}})
			r := objectValue(response["data"])
			if response["success"] != true || r["tmdbid"] != id || r["link_url"] != "https://www.themoviedb.org/tv/21" || r["vote_average"] != 8.2 || r["poster_path"] != "https://image.tmdb.org/t/p/w500/p.jpg" || len(slice(r["seasons"])) != 2 || objectValue(slice(r["seasons"])[0])["text"] != "第一季" {
				t.Fatal(id, response)
			}
			if id == "21" && r["rssid"] != float64(52) || id == "DB:17" && r["rssid"] != float64(51) || id == "BG:18" && r["rssid"] != nil {
				t.Fatal(id, r)
			}
		}
		old := searches.Load()
		_, matched := call(url.Values{"type": {"TV"}, "rssid": {"52"}})
		r = objectValue(matched["data"])
		if matched["success"] != true || r["tmdbid"] != float64(21) || r["rssid"] != "52" || searches.Load() != old {
			t.Fatal(matched)
		}
		_, movie := call(url.Values{"type": {"电影"}, "id": {"7"}})
		r = objectValue(movie["data"])
		if movie["success"] != true || r["vote_average"] != 7.6 || r["rssid"] != nil || r["poster_path"] != "https://assets.fanart.tv/fanart/movie.jpg" {
			t.Fatal(movie)
		}
		_, invalid := call(url.Values{"type": {"MOV"}, "id": {"8"}})
		if invalid["success"] != false || invalid["message"] != "无法查询到TMDB信息" {
			t.Fatal(invalid)
		}
	}
	token := loginForTest(t, pure, "admin", "password")
	checkTitle := func(title string, success bool) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"cmd": "media_info", "data": map[string]any{"type": "TV", "id": 0, "rssid": 0, "title": title, "year": "2022"}})
		w := nativeJSONRequest(pure, "POST", "/do", token, string(raw))
		var row map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &row) != nil || (row["code"] == float64(0)) != success {
			t.Fatal(w.Code, w.Body.String())
		}
		return row
	}
	before := searches.Load()
	checkTitle("无此剧", false)
	after := searches.Load()
	checkTitle("无此剧", false)
	if after == before || searches.Load() != after {
		t.Fatal("confirmed miss was not cached")
	}
	checkTitle("断线", false)
	interrupted := searches.Load()
	checkTitle("断线", false)
	if searches.Load() == interrupted {
		t.Fatal("provider outage was cached as a confirmed miss")
	}
	_, err = recognitioncache.Run(t.Context(), dbPath, "rename", recognitioncache.Request{Key: "[电视剧]星海-2022-None", Title: "用户修正的标题"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if r := checkTitle("星海", true); r["title"] != "用户修正的标题" || r["tmdbid"] != float64(21) || r["rssid"] != float64(52) {
		t.Fatal(r)
	}
	entry, err := recognitioncache.Lookup(t.Context(), dbPath, "[电视剧]星海-2022-None", false)
	if err != nil || entry.ID() != "21" {
		t.Fatal(entry, err)
	}
}
