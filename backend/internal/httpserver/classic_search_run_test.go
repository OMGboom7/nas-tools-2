package httpserver

import (
	"bytes"
	"encoding/base64"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
)

const classicSearchPath = "/api/v1/search/keyword"

func TestClassicSearchQuickPublication(t *testing.T) {
	f := newSubscriptionRunFixture(t)
	requests := 0
	broken := false
	upstream := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != "indexer.local" {
			t.Fatalf("unexpected host %s", r.URL.Hostname())
		}
		switch r.URL.Path {
		case "/api/v1/indexerstats":
			return jsonResponse(r, `{"indexers":[{"indexerId":42,"indexerName":"Selected"},{"indexerId":43,"indexerName":"Other"}]}`), nil
		case "/api/v1/search":
			requests++
			q := r.URL.Query()
			if q.Get("indexerIds") != "42" || q.Get("query") != "Movie" || q.Get("limit") != "100" {
				t.Fatal(q)
			}
			if broken {
				return nil, errors.New("provider unavailable")
			}
			return jsonResponse(r, `[
				{"indexerId":42,"title":"Movie.2026.1080p.WEB-DL.A","size":100,"seeders":2,"downloadUrl":"`+testMagnet+`"},
				{"indexerId":42,"title":"Movie.2026.720p.WEB-DL","size":100,"seeders":50,"downloadUrl":"`+testMagnet+`"},
				{"indexerId":42,"title":"Movie.2026.1080p.WEB-DL.B","size":100,"seeders":40,"downloadUrl":"`+testMagnet+`"}]`), nil
		default:
			t.Fatal(r.URL.Path)
			return nil, nil
		}
	})
	if err := f.runner.download.system.Set(t.Context(), "UserIndexerSites", `["Selected-prowlarr","Other-prowlarr"]`); err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(config.Config{ApplicationConfigPath: f.path, DisableLegacy: true}, upstream)
	if err != nil {
		t.Fatal(err)
	}
	post := func(filters string, code string) {
		t.Helper()
		r := performFormRequest(h, classicSearchPath, f.token, url.Values{"search_word": {"Movie"}, "unident": {"1"}, "filters": {filters}})
		if r.Code != 200 || !strings.Contains(r.Body.String(), `"code":`+code) {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	const selected = `{"site":["Selected(Prowlarr)"],"pix":"1080p"}`
	post(selected, "0")
	progress := nativeJSONRequest(h, "POST", "/do", f.token, `{"cmd":"refresh_process","data":{"type":"search"}}`)
	if progress.Code != 200 || !strings.Contains(progress.Body.String(), `"state":"completed"`) {
		t.Fatal(progress.Code, progress.Body.String())
	}
	stream := nativeJSONRequest(h, "GET", "/stream-progress?type=search", f.token, "")
	if stream.Code != 200 || !strings.Contains(stream.Body.String(), `"value":100`) {
		t.Fatal(stream.Code, stream.Body.String())
	}
	var first, last int
	var name, link string
	if err := f.db.QueryRow("SELECT ID,TORRENT_NAME,ENCLOSURE FROM SEARCH_RESULT_INFO ORDER BY ID LIMIT 1").Scan(&first, &name, &link); err != nil || !strings.HasSuffix(name, ".B") || link != testMagnet {
		t.Fatal(first, name, link, err)
	}
	countRows := func(want int) {
		t.Helper()
		var n int
		if err := f.db.QueryRow("SELECT COUNT(*) FROM SEARCH_RESULT_INFO").Scan(&n); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	countRows(2)
	broken = true
	post(selected, "-1")
	progress = performFormRequest(h, "/api/v1/system/progress", f.token, url.Values{"type": {"search"}})
	if progress.Code != 200 || !strings.Contains(progress.Body.String(), `"state":"failed"`) {
		t.Fatal(progress.Code, progress.Body.String())
	}
	post("{", "-1")
	countRows(2)
	if err := f.db.QueryRow("SELECT MAX(ID) FROM SEARCH_RESULT_INFO").Scan(&last); err != nil || last != first+1 {
		t.Fatal(last, err)
	}
	broken = false
	post(`{"site":"Unavailable"}`, "1")
	if requests != 2 {
		t.Fatal("unselected site was searched", requests)
	}
	countRows(0)
	resp := nativeJSONRequest(h, "POST", "/do", f.token, `{"cmd":"search","data":{"search_word":"Movie","unident":true,"filters":`+selected+`}}`)
	if resp.Code != 200 || !strings.Contains(resp.Body.String(), `"code":0`) {
		t.Fatal(resp.Code, resp.Body.String())
	}
	if err := f.db.QueryRow("SELECT MIN(ID) FROM SEARCH_RESULT_INFO").Scan(&first); err != nil || first <= last {
		t.Fatal("result IDs were reused", first, last, err)
	}
	countRows(2)
	// Old clients also send multipart forms. Without an identification source,
	// a normal search still publishes releases using the submitted title.
	if err := config.NewStore(f.path).Update(map[string]any{"app.rmt_tmdbkey": ""}); err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for k, v := range map[string]string{"search_word": "Movie", "filters": selected} {
		if err := form.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, classicSearchPath, &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", f.token)
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"success":true`) {
		t.Fatal(res.Code, res.Body.String())
	}
	countRows(2)
}

func TestClassicSearchIdentifiedEpisodeAndReads(t *testing.T) {
	f := newSubscriptionRunFixture(t)
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() == "tmdb.test" && r.URL.Path == "/3/tv/200" {
			return jsonResponse(r, `{"id":200,"name":"Show","original_name":"Show","original_language":"en","number_of_seasons":1,"first_air_date":"2026-01-01","seasons":[{"season_number":1,"episode_count":3,"air_date":"2026-01-01"}]}`), nil
		}
		return f.transport.RoundTrip(r)
	})
	h, err := newHandler(config.Config{ApplicationConfigPath: f.path, DisableLegacy: true}, transport)
	if err != nil {
		t.Fatal(err)
	}
	for _, local := range []bool{false, true} {
		if err := config.NewStore(f.path).Update(map[string]any{"laboratory.quick_search": local}); err != nil {
			t.Fatal(err)
		}
		form := url.Values{"search_word": {"Show S01E02"}, "media_type": {"电视剧"}}
		if local {
			form.Set("tmdbid", "200")
		}
		r := performFormRequest(h, classicSearchPath, f.token, form)
		if r.Code != 200 || !strings.Contains(r.Body.String(), `"success":true`) {
			t.Fatal(local, r.Code, r.Body.String())
		}
	}
	var count int
	if err := f.db.QueryRow("SELECT COUNT(*) FROM SEARCH_RESULT_INFO WHERE TYPE='TV' AND TMDBID='200' AND ES_STRING='S01 E02'").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	for _, path := range []string{"/api/v1/search/result", "/do"} {
		r := nativeJSONRequest(h, "POST", path, f.token, `{"cmd":"get_search_result"}`)
		if r.Code != 200 || !strings.Contains(r.Body.String(), `"total":1`) || !strings.Contains(r.Body.String(), "Show.S01E02") || strings.Contains(r.Body.String(), "Show.S01E03") {
			t.Fatal(r.Code, r.Body.String())
		}
	}
}

func TestClassicSearchRequiresCurrentPermission(t *testing.T) {
	f := newSubscriptionRunFixture(t)
	created := performFormRequest(f.handler, "/api/v1/user/manage", f.token, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"strong-password"}, "pris": {"下载管理"}})
	if created.Code != 200 {
		t.Fatal(created.Body.String())
	}
	viewer := loginForTest(t, f.handler, "viewer", "strong-password")
	for _, tc := range []struct{ path, body string }{{classicSearchPath, ""}, {"/api/v1/search/result", ""}, {"/do", `{"cmd":"search","data":{"search_word":"Movie"}}`}, {"/do", `{"cmd":"get_search_result"}`}} {
		for token, want := range map[string]int{"": 401, viewer: 403} {
			r := nativeJSONRequest(f.handler, http.MethodPost, tc.path, token, tc.body)
			if r.Code != want {
				t.Fatal(tc.path, r.Code, r.Body.String())
			}
		}
	}
	if f.queries != 0 {
		t.Fatal(f.queries)
	}
}

func TestClassicSearchBuiltinAlternateTitle(t *testing.T) {
	f := newSubscriptionRunFixture(t)
	catalogPath := filepath.Join(filepath.Dir(f.path), "catalog.bin")
	catalog := `{"indexer":[{"id":"tracker","name":"Catalog","language":"en","domain":"https://tracker.test/","search":{"paths":[{"type":"all","path":"all"},{"type":"tv","path":"shows"}],"params":{"q":"{keyword}"}},"torrents":{"list":{"selector":"article"},"fields":{"title":{"selector":"h1"},"download":{"selector":"a","attribute":"href"},"labels":{"selector":"em"},"size":{"text":100}}}}],"conf":{}}`
	if err := os.WriteFile(catalogPath, []byte(base64.StdEncoding.EncodeToString([]byte(catalog))), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	upstream := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Hostname() {
		case "tmdb.test":
			if r.URL.Path != "/3/tv/200" {
				t.Fatal(r.URL.Path)
			}
			return jsonResponse(r, `{"id":200,"name":"虚构剧","original_name":"Show","original_language":"en","number_of_seasons":1,"first_air_date":"2026-01-01","seasons":[{"season_number":1,"air_date":"2026-01-01"}]}`), nil
		case "tracker.test":
			if r.URL.Path != "/shows" || r.URL.Query().Get("q") != "Show" || r.Header.Get("Cookie") != "sid=fixture" {
				t.Fatal(r.URL, r.Header.Get("Cookie"))
			}
			calls++
			return jsonResponse(r, `<article><h1>Show.S01E02.1080p</h1><a href="/download?id=9">get</a><em>奖项</em><em>字幕</em></article>`), nil
		default:
			t.Fatal(r.URL.Hostname())
			return nil, nil
		}
	})
	if err := config.NewStore(f.path).Update(map[string]any{"laboratory.quick_search": true}); err != nil {
		t.Fatal(err)
	}
	siteStore, err := siteconfig.Open(filepath.Join(filepath.Dir(f.path), "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer siteStore.Close()
	if _, err := siteStore.Upsert(t.Context(), siteconfig.Site{Name: "Fixture", SignURL: "https://tracker.test/", Cookie: "sid=fixture", Priority: "7", Note: `{"rule":"-1"}`}); err != nil {
		t.Fatal(err)
	}
	if err := f.runner.download.system.Set(t.Context(), "UserIndexerSites", `["tracker"]`); err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(config.Config{ApplicationConfigPath: f.path, SiteCatalogPath: catalogPath, DisableLegacy: true}, upstream)
	if err != nil {
		t.Fatal(err)
	}
	r := performFormRequest(h, classicSearchPath, f.token, url.Values{"search_word": {"虚构剧 第1季 第2集"}, "tmdbid": {"200"}, "media_type": {"电视剧"}, "filters": {`{"site":["Fixture"],"include":"字幕"}`}})
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"code":0`) || calls != 1 {
		t.Fatal(r.Code, r.Body.String(), calls)
	}
	var name, labels, episode string
	var priority int
	err = f.db.QueryRow("SELECT TITLE,NOTE,ES_STRING,SITE_ORDER FROM SEARCH_RESULT_INFO").Scan(&name, &labels, &episode, &priority)
	if err != nil || name != "虚构剧" || labels != "奖项|字幕" || episode != "S01 E02" || priority != 93 {
		t.Fatal(name, labels, episode, priority, err)
	}
	var n int
	if err = f.db.QueryRow("SELECT COUNT(*) FROM INDEXER_STATISTICS WHERE INDEXER='Fixture' AND RESULT='Y'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
