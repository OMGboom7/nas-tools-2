package httpserver

import (
	"bytes"

	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
	"github.com/0xforee/nas-tools/backend/internal/wordconfig"
	"gopkg.in/yaml.v3"
)

func TestMediaTitleSearchLegacyAndReact(t *testing.T) {
	dir := t.TempDir()
	var requests atomic.Int32
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		switch r.URL.Path {
		case "/3/search/tv":
			if r.URL.Query().Get("query") != "星海" || r.URL.Query().Get("api_key") != "season-key" {
				t.Errorf("unexpected title lookup %s", r.URL.Path)
			}
			return jsonResponse(r, `{"results":[{"id":71,"name":"星海","original_name":"Star","first_air_date":"2022-01-02","original_language":"zh","overview":" 概述 ","vote_average":8.25,"genre_ids":[16],"poster_path":"/71.jpg","episode_run_time":[24],"networks":[{"name":"TV"}]}]}`), nil
		case "/api/v2/search/weixin":
			if r.URL.Query().Get("q") != "星海" {
				t.Errorf("unexpected Douban title %q", r.URL.Query().Get("q"))
			}
			return jsonResponse(r, `{"items":[{"type_name":"电视剧","target":{"id":"17","title":"星海 第一季","year":"2021"}},{"type_name":"电视剧","target":{"id":"18","title":"星海 第二季","year":"2022","card_subtitle":" 豆瓣简介 ","rating":{"value":9.5}}}]}`), nil
		default:
			t.Errorf("unexpected upstream %s", r.URL.Path)
			return jsonResponse(r, `{}`), nil
		}
	})
	mixed, _, _ := nativeSiteFixtureAt(t, dir, transport)
	path := filepath.Join(dir, "config.yaml")
	configureTMDBSeasonTest(t, filepath.Join(dir, "user.db"))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("laboratory:\n  use_douban_titles: true\n")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	pure, err := newHandler(config.Config{ApplicationConfigPath: path, DisableLegacy: true}, transport)
	if err != nil {
		t.Fatal(err)
	}
	const keyword = "星海 第二季 第三集"
	for _, h := range []http.Handler{mixed, pure} {
		token := loginForTest(t, h, "admin", "password")
		for _, test := range []struct {
			method, path, body string
			douban             bool
		}{
			{"POST", "/api/v1/media/search", url.Values{"keyword": {keyword}, "searchtype": {"tmdb"}}.Encode(), true},
			{"POST", "/do", `{"cmd":"search_media_infos","data":{"keyword":"星海 第二季 第三集","searchtype":"tmdb"}}`, false},
			{"GET", "/api/v1/media/search?" + url.Values{"keyword": {keyword}, "source": {"tmdb"}, "page": {"1"}}.Encode(), "", false},
		} {
			run := func(tok string) *httptest.ResponseRecorder {
				r := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
				r.Header.Set("Authorization", tok)
				typ := "application/x-www-form-urlencoded"
				if test.path == "/do" {
					typ = "application/json"
				}
				r.Header.Set("Content-Type", typ)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				return w
			}
			before := requests.Load()
			if w := run(""); w.Code != 401 || before != requests.Load() {
				t.Fatal("unauthorized", w.Code, w.Body.String())
			}
			w := run(token)
			var data struct {
				Code    int
				Success bool
				Result  []map[string]any
				Data    struct{ Result []map[string]any }
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || data.Code != 0 {
				t.Fatal(w.Code, w.Body.String())
			}
			rows := data.Result
			if test.path != "/do" {
				if !data.Success {
					t.Fatal(w.Body.String())
				}
				rows = data.Data.Result
			}
			if len(rows) != 1 {
				t.Fatal(w.Body.String())
			}
			r := rows[0]
			if len(r) < 60 || text(r["episode"]) != "[3]" || text(r["season"]) != "[2]" || r["site"] != nil || r["enclosure"] != nil || r["title"] != "星海 第二季 第3集" {
				t.Fatal(r)
			}
			if test.douban {
				if r["id"] != "DB:18" || r["douban_id"] != "18" || r["link"] != "https://movie.douban.com/subject/18" {
					t.Fatal(r)
				}
			} else if r["id"] != float64(71) || r["type"] != "动漫" || r["image"] != "https://image.tmdb.org/t/p/w500/71.jpg" || r["vote"] != 8.2 || r["overview"] != "概述" || r["runtime"] != float64(24) {
				t.Fatal(r)
			}
		}
	}
	words, err := wordconfig.Open(filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer words.Close()
	settings, err := systemconfig.Open(filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	store := config.NewStore(path)
	api := mediaTitleCatalog{mediaDetailAPI: mediaDetailAPI{service: subscriptionService{words: words, systemConfig: settings, configStore: store, client: &http.Client{Transport: transport}}}, categories: mediaCategoryAPI{config: store, configPath: path}}
	chat, err := api.search(t.Context(), catalogQuery{Keyword: keyword, Source: "tmdb"}, true)
	if err != nil || len(chat) != 1 || chat[0]["kind"] != "动漫" || objectValue(chat[0]["tmdb"])["media_type"] != "电视剧" || text(chat[0]["original"]) != keyword {
		t.Fatal(chat, err)
	}
	// Build a menu from both sources, then select by its saved position with
	// a fresh command invocation, just as the chat receiver does after restart.
	douban, err := api.search(t.Context(), catalogQuery{Keyword: keyword, Source: "douban"}, true)
	if err != nil || len(douban) != 1 {
		t.Fatal(douban, err)
	}
	call := func(op string, query map[string]any) map[string]any {
		t.Helper()
		query["channel"], query["sender"] = "SLACK/catalog-fixture", "viewer"
		raw, err := json.Marshal(query)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if err := SearchTitlesCommand(t.Context(), path, op, bytes.NewReader(raw), &out); err != nil {
			t.Fatal(err)
		}
		var reply map[string]any
		if err := json.Unmarshal([]byte(out.String()), &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	start := call("start", map[string]any{"message": "订阅 星海"})
	menu := call("choices", map[string]any{"revision": start["revision"], "choices": append(chat, douban...)})
	if menu["action"] != "menu" {
		t.Fatal(menu)
	}
	reply := call("start", map[string]any{"message": "2"})
	selected := objectValue(reply["selected"])
	if reply["action"] != "subscribe" || selected["tmdb_id"] != "DB:18" || text(selected["begin_episode"]) != "3" || selected["kind"] != "电视剧" {
		t.Fatal(reply)
	}

}

func TestMediaTitleCatalogArtwork(t *testing.T) {
	var calls atomic.Int32
	raw := json.RawMessage(`{"id":8,"title":"Film","release_date":"2025-01-01","backdrop_path":"/background.jpg"}`)
	var items []catalogCandidate
	for range 2 {
		base, ep := classicLocalTitle("Film", wordconfig.ProcessResult{Title: "Film"}, mediameta.Metadata{Title: "Film"})
		c, err := catalogTMDBCandidate(tmdbTitleChoice{Kind: "movie", Info: raw}, base, ep, ep, "https://image.tmdb.org", yaml.Node{})
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, c)
	}
	catalogArtwork(t.Context(), roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Path != "/v3/movies/8" {
			t.Error(r.URL.Path)
		}
		return jsonResponse(r, `{"tmdb_id":"8","movieposter":[{"url":"https://assets.fanart.tv/fanart/poster.jpg"}],"moviethumb":[{"url":"https://assets.fanart.tv/fanart/thumb.jpg"}]}`), nil
	}), items)
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	for _, item := range items {
		if item.row["backdrop"] != "https://assets.fanart.tv/fanart/thumb.jpg" || item.row["poster"] != "https://assets.fanart.tv/fanart/poster.jpg" || item.row["image"] != "" {
			t.Fatal(item.row)
		}
	}
}
