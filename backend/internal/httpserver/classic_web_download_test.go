package httpserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
)

func TestClassicWebDownloadRoutes(t *testing.T) {
	f := newSubscriptionRunFixture(t)
	const gid = "0123456789abcdef"
	var adds, fetches int
	var uncertain bool
	upstream := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Hostname() {
		case "webservice.fanart.tv":
			return jsonResponse(r, `{"tmdb_id":"100","moviethumb":[{"url":"https://assets.fanart.tv/fixture.jpg"}]}`), nil
		case "aria.local":
			var rpc struct {
				ID, Method string
				Params     []any
			}
			if err := json.NewDecoder(r.Body).Decode(&rpc); err != nil {
				t.Fatal(err)
			}
			if rpc.Method != "aria2.addUri" || len(rpc.Params) != 2 {
				t.Fatalf("unexpected RPC %s", rpc.Method)
			}
			if objectValue(rpc.Params[1])["dir"] != "/downloads" {
				t.Fatal("directory missing", rpc.Params[1])
			}
			adds++
			if uncertain {
				return nil, errors.New("lost response")
			}
			return jsonResponse(r, `{"jsonrpc":"2.0","result":"`+gid+`","id":"`+rpc.ID+`"}`), nil
		case "tracker.local":
			fetches++
			if r.Header.Get("Cookie") != "session=fixture" || r.Header.Get("Referer") != "http://tracker.local/detail" {
				t.Error("tracker session lost")
			}
			if r.Method == "GET" {
				return jsonResponse(r, `<html>下载种子文件<form action="/confirm"><input name="id" value="2"></form></html>`), nil
			}
			if r.URL.Path != "/confirm" || r.FormValue("id") != "2" {
				t.Fatal("confirmation", r.URL.Path)
			}
			return jsonResponse(r, testMagnet), nil
		default:
			return f.transport.RoundTrip(r)
		}
	})
	dl, err := f.runner.download.downloaders.Upsert(t.Context(), downloaderconfig.Downloader{Name: "Fixture aria", Type: "aria2", Enabled: 1, Config: `{"host":"http://aria.local","port":6800}`, DownloadDir: `[{"save_path":"/downloads"}]`})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.runner.download.system.Set(t.Context(), "DefaultDownloader", text(dl.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err = f.runner.download.service.sites.Upsert(t.Context(), siteconfig.Site{Name: "Tracker", SignURL: "http://tracker.local/", Cookie: "session=fixture", Note: `{"referer":"Y"}`}); err != nil {
		t.Fatal(err)
	}
	build := func() http.Handler {
		t.Helper()
		h, err := newHandler(config.Config{ApplicationConfigPath: f.path, DisableLegacy: true}, upstream)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := build()
	form := func(path string, v url.Values, want string) {
		t.Helper()
		r := performFormRequest(h, path, f.token, v)
		if r.Code != 200 || !strings.Contains(r.Body.String(), want) {
			t.Fatal(path, r.Code, r.Body.String())
		}
	}
	form(classicSearchPath, url.Values{"search_word": {"Movie"}, "unident": {"1"}}, `"code":0`)
	var id, title string
	if err = f.db.QueryRow("SELECT ID,TORRENT_NAME FROM SEARCH_RESULT_INFO LIMIT 1").Scan(&id, &title); err != nil {
		t.Fatal(err)
	}
	route := "/api/v1/download/"
	if r := performFormRequest(h, route+"search", "", url.Values{"id": {id}}); r.Code != 401 {
		t.Fatal(r.Code)
	}
	form(route+"search", url.Values{"id": {"9999"}}, "搜索结果已过期")
	form(route+"item", url.Values{"title": {title}, "enclosure": {"file:///tmp/test"}}, "下载链接无效")
	form(route+"search", url.Values{"id": {id}}, `"task_id":"`+gid+`"`)
	h = build()
	link := url.Values{"title": {title}, "enclosure": {"http://tracker.local/start"}, "page_url": {"http://tracker.local/detail"}, "site": {"Tracker"}, "downloadvolumefactor": {"0"}}
	form(route+"item", link, `"task_id":"`+gid+`"`)
	for cmd, data := range map[string]map[string]string{"download": {"id": id}, "download_link": {"title": title, "enclosure": testMagnet}} {
		body, _ := json.Marshal(map[string]any{"cmd": cmd, "data": data})
		r := nativeJSONRequest(h, "POST", "/do", f.token, string(body))
		if r.Code != 200 || !strings.Contains(r.Body.String(), gid) {
			t.Fatal(cmd, r.Code, r.Body.String())
		}
	}
	if adds != 1 || fetches != 2 {
		t.Fatal("unexpected requests", adds, fetches)
	}
	for _, q := range []string{"SELECT count(*) FROM DOWNLOAD_HISTORY WHERE DOWNLOAD_ID='" + gid + "' AND TMDBID='100'", "SELECT count(*) FROM GO_BUSINESS_EVENTS WHERE KIND='download_start'"} {
		var n int
		if err = f.db.QueryRow(q).Scan(&n); err != nil || n != 1 {
			t.Fatal(q, n, err)
		}
	}
	if _, err = f.db.Exec("UPDATE GO_SEARCH_RESULT_SOURCE SET DOCUMENT=? WHERE ID=?", `{"HitAndRun":true}`, id); err != nil {
		t.Fatal(err)
	}
	form(route+"item", url.Values{"title": {title}, "enclosure": {testMagnet}}, "做种要求")
	form(route+"search", url.Values{"id": {id}}, "做种要求")
	uncertain = true
	v := url.Values{"title": {title}, "enclosure": {"magnet:?xt=urn:btih:" + strings.Repeat("c", 40)}}
	form(route+"item", v, "回执待核对")
	form(route+"item", v, "回执待核对")
	if adds != 2 {
		t.Fatal("ambiguous task resubmitted", adds)
	}
}
