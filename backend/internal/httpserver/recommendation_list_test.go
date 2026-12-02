package httpserver

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func TestRecommendationListLegacyRoutesAndSources(t *testing.T) {
	dir := t.TempDir()
	calls := []string{}
	const movie = `{"id":71,"media_type":"movie","title":"春日","release_date":"2026-03","vote_average":8.25,"poster_path":"/poster.jpg"}`
	const series = `{"id":81,"media_type":"tv","name":"夜路","first_air_date":"2025","vote_average":9}`
	const dbItem = `{"id":"17","type":"movie","title":"春日","rating":{"value":"8.8"},"cover_url":"https://image.test/s_ratio_poster/a.jpg","card_subtitle":"2026 / 剧情"}`
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		p, q := r.URL.Path, r.URL.Query()
		calls = append(calls, p)
		switch {
		case strings.HasPrefix(p, "/3/person/"):
			return jsonResponse(r, `{"id":42,"cast":[`+series+`]}`), nil
		case strings.HasPrefix(p, "/3/"):
			if q.Get("page") != "2" {
				t.Errorf("provider page %s: %v", p, q.Get("page"))
			}
			if p == "/3/discover/movie" && q.Get("with_genres") != "16" {
				t.Error("lost genre")
			}
			return jsonResponse(r, `{"results":[`+movie+`,`+series+`]}`), nil
		case strings.HasPrefix(p, "/api/v2/"):
			if q.Get("start") != "20" || q.Get("count") != "20" {
				t.Error("lost collection page")
			}
			if strings.HasSuffix(p, "/recommend") {
				if q.Get("sort") != "S" || q.Get("tags") != "喜剧" {
					t.Error("lost Douban filters")
				}
				return jsonResponse(r, `{"items":[`+dbItem+`,{"id":"19","type":"tv","title":"no poster"}]}`), nil
			}
			return jsonResponse(r, `{"subject_collection_items":[`+dbItem+`]}`), nil
		case p == "/calendar":
			return jsonResponse(r, `[{"weekday":{"id":1,"cn":"星期一"},"items":[]},{"weekday":{"id":2,"cn":"星期二"},"items":[{"id":8,"name":"Original","name_cn":"夜路","rating":{"score":8.3},"air_date":"2026-04","images":{"large":"/8.jpg"}}]}]`), nil
		default:
			t.Errorf("unexpected request %s", p)
			return jsonResponse(r, `{}`), nil
		}
	})
	mixed, _, _ := nativeSiteFixtureAt(t, dir, transport)
	path := filepath.Join(dir, "config.yaml")
	configureTMDBSeasonTest(t, filepath.Join(dir, "user.db"))
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec("CREATE TABLE IF NOT EXISTS DOWNLOAD_HISTORY(ID INTEGER PRIMARY KEY,TITLE,YEAR,TYPE,TMDBID,SE,VOTE,POSTER,OVERVIEW,TORRENT,ENCLOSURE,SITE,DESC,DOWNLOADER,DOWNLOAD_ID,SAVE_PATH,DATE)")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("INSERT INTO DOWNLOAD_HISTORY(TITLE,TYPE,TMDBID,TORRENT,VOTE,DATE) VALUES('已下载','电影','73','资源名','9.1','2099-04-03')")
	if err != nil {
		t.Fatal(err)
	}
	pure, err := newHandler(config.Config{ApplicationConfigPath: path, DisableLegacy: true}, transport)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO RSS_MOVIES (ID,NAME,TMDBID,YEAR) VALUES (631,'春日','DB:17','2026')"); err != nil {
		t.Fatal(err)
	}
	for _, h := range []http.Handler{mixed, pure} {
		token := loginForTest(t, h, "admin", "password")
		type check struct{ typ, sub, path string }
		checks := []check{
			{"MOV", "hm", "/3/movie/popular"}, {"TV", "ht", "/3/tv/popular"}, {"MOV", "nm", "/3/movie/now_playing"}, {"TV", "nt", "/3/tv/on_the_air"}, {"TRENDING", "", "/3/trending/all/week"}, {"DISCOVER", "MOV", "/3/discover/movie"}, {"MOV", "sim", "/3/movie/71/similar"}, {"TV", "more", "/3/tv/71/recommendations"}, {"ALL", "person", "/3/person/42/combined_credits"}, {"ALL", "bangumi", "/calendar"}, {"DOUBANTAG", "TV", "/api/v2/tv/recommend"}, {"DOWNLOADED", "", ""}, {"SEARCH", "", ""}, {"MOV", "unknown", ""},
		}
		for sub, list := range map[string]string{"dbom": "movie_showing", "dbhm": "movie_hot_gaia", "dbht": "tv_hot", "dbdh": "tv_animation", "dbnm": "movie_soon", "dbzy": "show_hot", "dbtop": "movie_top250", "dbct": "tv_chinese_best_weekly", "dbgt": "tv_global_best_weekly"} {
			checks = append(checks, check{"ALL", sub, "/api/v2/subject_collection/" + list + "/items"})
		}
		for _, c := range checks {
			page := "2"
			if c.sub == "bangumi" || c.sub == "person" || c.typ == "DOWNLOADED" {
				page = "1"
			}
			fields := map[string]any{"type": c.typ, "subtype": c.sub, "page": page, "tmdbid": "71", "personid": "42", "week": "2", "params": map[string]any{"tags": "喜剧", "sort": "S", "with_genres": "16"}}
			form := url.Values{}
			for k, v := range fields {
				if k == "params" {
					raw, _ := json.Marshal(v)
					form.Set(k, string(raw))
				} else {
					form.Set(k, text(v))
				}
			}
			raw, _ := json.Marshal(map[string]any{"cmd": "get_recommend", "data": fields})
			for _, command := range []bool{false, true} {
				endpoint, body, content := "/api/v1/recommend/list", form.Encode(), "application/x-www-form-urlencoded"
				if command {
					endpoint, body, content = "/do", string(raw), "application/json"
				}
				req := httptest.NewRequest("POST", endpoint, strings.NewReader(body))
				req.Header.Set("Content-Type", content)
				req.Header.Set("Authorization", token)
				before := len(calls)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				var result struct {
					Items   []map[string]any
					Data    struct{ Items []map[string]any }
					Success bool
				}
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || !command && !result.Success {
					t.Fatal(c, command, w.Code, w.Body.String())
				}
				rows := result.Items
				if !command {
					rows = result.Data.Items
				}
				if c.path != "" && (len(calls) != before+1 || calls[before] != c.path) {
					t.Fatal(c, calls[before:])
				}
				if c.path == "" && len(calls) != before {
					t.Fatal(c, calls[before:])
				}
				if c.typ == "SEARCH" || c.sub == "unknown" {
					if rows == nil || len(rows) != 0 {
						t.Fatal(c, rows)
					}
					continue
				}
				if len(rows) == 0 {
					t.Fatal(c, "missing rows")
				}
				r := rows[0]
				if _, ok := r["fav"]; !ok {
					t.Fatal("missing state", c, r)
				}
				switch {
				case strings.HasPrefix(c.path, "/api/v2/"):
					if len(rows) != 1 || r["id"] != "DB:17" || r["fav"] != "1" || r["year"] != "2026" || r["image"] != "https://image.test/m_ratio_poster/a.webp" {
						t.Fatal(c, rows)
					}
				case c.sub == "bangumi":
					if r["id"] != "BG:8" || r["weekday"] != "星期二" || r["title"] != "夜路" {
						t.Fatal(r)
					}
				case c.typ == "DOWNLOADED":
					if r["id"] != "73" || r["overview"] != "资源名" || r["vote"] != "9.1" || r["image"] != nil {
						t.Fatal(r)
					}
				case c.typ == "DISCOVER":
					if len(rows) != 1 {
						t.Fatal("missing poster filter", rows)
					}
				case c.sub == "hm":
					if r["vote"].([]any)[0] != 8.2 || r["id"] != float64(71) {
						t.Fatal(r)
					}
				}
			}
		}
		for _, tc := range []struct {
			token, body string
			status      int
		}{{"", "type=TV&subtype=ht&page=1", 401}, {token, "type=TV&subtype=ht", 400}, {token, "type=TV&subtype=ht&page=x", 400}} {
			r := httptest.NewRequest("POST", "/api/v1/recommend/list", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Authorization", tc.token)
			before := len(calls)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status || before != len(calls) {
				t.Fatal(w.Code, w.Body.String())
			}
		}
	}
}
