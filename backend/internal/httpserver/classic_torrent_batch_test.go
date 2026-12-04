package httpserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
)

func TestClassicTorrentBatchSharesUploadsHistoryAndPartialReceipts(t *testing.T) {
	f := newSubscriptionRunFixture(t)
	filename := "Movie.2026.1080p.torrent"
	data := []byte("d4:infod6:lengthi10e4:name9:Movie.mkvee")
	adds, fetches := 0, 0
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Hostname() {
		case "webservice.fanart.tv":
			return jsonResponse(r, `{"tmdb_id":"100"}`), nil
		case "tracker.local":
			fetches++
			if r.Header.Get("Cookie") != "test=fixture" {
				t.Fatal("site session missing")
			}
			res := jsonResponse(r, strings.Replace(string(data), "i10e", "i12e", 1))
			res.Header.Set("Content-Type", "application/x-bittorrent")
			res.Header.Set("Content-Disposition", `attachment; filename="Movie.2026.site.torrent"`)
			return res, nil
		case "aria.local":
			var q struct {
				ID, Method string
				Params     []any
			}
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				t.Fatal(err)
			}
			if q.Method != "aria2.addTorrent" || objectValue(q.Params[len(q.Params)-1])["dir"] != "/chosen" {
				t.Fatal("unexpected submission", q.Method, q.Params)
			}
			adds++
			return jsonResponse(r, fmt.Sprintf(`{"jsonrpc":"2.0","result":"%016x","id":"%s"}`, adds, q.ID)), nil
		default:
			return f.transport.RoundTrip(r)
		}
	})
	dl, err := f.runner.download.downloaders.Upsert(t.Context(), downloaderconfig.Downloader{Name: "Batch fixture", Type: "aria2", Enabled: 1, Config: `{"host":"aria.local","port":"6800"}`, DownloadDir: "[]"})
	if err != nil {
		t.Fatal(err)
	}
	profile, err := f.runner.download.downloaders.UpsertSetting(t.Context(), downloaderconfig.DownloadSetting{Name: "Batch", DownloaderID: text(dl.ID)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.runner.download.service.sites.Upsert(t.Context(), siteconfig.Site{Name: "Tracker", SignURL: "http://tracker.local/", Cookie: "test=fixture"})
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(config.Config{ApplicationConfigPath: f.path, DisableLegacy: true}, transport)
	if err != nil {
		t.Fatal(err)
	}
	upload := func(token string, b []byte, status int) map[string]any {
		t.Helper()
		var form bytes.Buffer
		mw := multipart.NewWriter(&form)
		part, err := mw.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		part.Write(b)
		mw.Close()
		req := httptest.NewRequest("POST", "/upload", &form)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("Authorization", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var result map[string]any
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal("upload", w.Code, w.Body.String())
		}
		return result
	}
	post := func(token, cmd string, fields map[string]any, status int) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"cmd": cmd, "data": fields})
		r := nativeJSONRequest(h, "POST", "/do", token, string(body))
		var result map[string]any
		if r.Code != status || json.Unmarshal(r.Body.Bytes(), &result) != nil {
			t.Fatal("classic", cmd, r.Code, r.Body.String())
		}
		return result
	}
	upload("", data, 401)
	upload(f.token, []byte("invalid"), 400)
	reference := upload(f.token, data, 200)
	if len(text(reference["digest"])) != 64 {
		t.Fatal(reference)
	}
	// A second account with download permission cannot refer to the first account's staged files.
	performFormRequest(h, "/api/v1/user/manage", f.token, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"fixture-pass"}, "pris": {"下载管理"}})
	viewer := loginForTest(t, h, "viewer", "fixture-pass")
	input := map[string]any{"files": []any{map[string]any{"upload": reference}}, "dl_setting": profile.ID, "dl_dir": "/chosen", "urls": []string{"http://tracker.local/download", "http://unknown.fixture/file"}}
	if r := post(viewer, "download_torrent", input, 200); r["code"] == 0.0 || adds != 0 {
		t.Fatal(r)
	}
	r := post(f.token, "download_torrent", input, 200)
	if r["code"] == 0.0 || len(r["tasks"].([]any)) != 2 || adds != 2 || fetches != 1 {
		t.Fatal(r, adds, fetches)
	}
	delete(input, "urls")
	r = post(f.token, "download_torrent", input, 200)
	if r["code"] != 0.0 || len(r["tasks"].([]any)) != 1 || adds != 2 {
		t.Fatal("receipt reuse", r, adds)
	}
	r = post(f.token, "get_downloaded", map[string]any{}, 200)
	rows := r["Items"].([]any)
	if len(rows) != 1 {
		t.Fatal("newest history per title", rows)
	}
	row := objectValue(rows[0])
	if row["site"] != "WEB" || row["overview"] != "Movie.2026.site.torrent" || row["type"] != "MOV" || row["tmdbid"] != "100" {
		t.Fatal(row)
	}
	if r := post(f.token, "get_downloaded", map[string]any{"page": "2"}, 200); len(r["Items"].([]any)) != 0 {
		t.Fatal(r)
	}
	post(f.token, "get_downloaded", map[string]any{"page": "oops"}, 400)
	var history bytes.Buffer
	if err := DownloadPageCommand(t.Context(), f.path, "get_downloaded", strings.NewReader("{}"), &history); err != nil || !strings.Contains(history.String(), "Movie.2026.site.torrent") {
		t.Fatal("helper history", err, history.String())
	}
}
