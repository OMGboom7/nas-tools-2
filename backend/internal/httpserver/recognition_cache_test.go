package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/recognitioncache"
)

func TestCacheAdministrationChangesNativeRecognition(t *testing.T) {
	h, token, db := nativeServicesFixture(t, "", nil, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "tmdb.test" || r.URL.Path != "/3/tv/100" {
			t.Fatalf("unexpected lookup: %s", r.URL)
		}
		return jsonResponse(r, `{"id":100,"name":"Original","first_air_date":"2024-01-01"}`), nil
	}))
	if err := config.NewStore(filepath.Join(filepath.Dir(db), "config.yaml")).Update(map[string]any{"app.rmt_tmdbkey": "fixture", "app.tmdb_domain": "tmdb.test"}); err != nil {
		t.Fatal(err)
	}
	call := func(op, body, auth string, status int) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/recognition-cache/"+op, strings.NewReader(body))
		req.Header.Set("Authorization", auth)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s got %d %s", op, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	ctx := context.Background()
	key := "[电视剧]Example-2024-0"
	r := nativeRecognition{cacheKey: key, detail: tmdbMediaDetails{ID: 100}, data: map[string]any{"title": "Original", "type": "电视剧", "year": "2024"}}
	if err := r.rememberRSSIdentity(ctx, db); err != nil {
		t.Fatal(err)
	}
	call("list", `{"page":1}`, "", 401)
	if list := call("list", `{"page":1,"search":"EXAMPLE"}`, token, 200); !strings.Contains(list, key) {
		t.Fatal(list)
	}
	edit := `{"key":"[电视剧]Example-2024-0","title":"剧集修订","expected":{"id":"100","title":"Original"}}`
	call("rename", edit, token, 200)
	call("delete", edit, token, 409)
	resp := performFormRequest(h, "/api/v1/service/name/test", token, url.Values{"name": {"Example.2024.S00E01"}})
	var got struct{ Data map[string]any }
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil || got.Data["title"] != "剧集修订" || got.Data["season_episode"] != "S00E01" {
		t.Fatalf("%d %s", resp.Code, resp.Body.String())
	}
	call("clear", "{}", token, 400)
	call("clear", `{"confirm":true}`, token, 200)
	if e, err := recognitioncache.Lookup(ctx, db, key, false); e != nil || err != nil {
		t.Fatal(e, err)
	}
}

func TestOriginalCacheFormsAndCommandsShareNativeEntries(t *testing.T) {
	h, token, db := nativeServicesFixture(t, "", nil, nil)
	const key = "[电影]A+B & 特别篇?/-None"
	const other = "keep"
	put := func() {
		t.Helper()
		_, err := recognitioncache.Run(t.Context(), db, "put", recognitioncache.Request{Entries: map[string]recognitioncache.Entry{
			key: {"id": 45, "title": "Original"}, other: {"id": 46, "title": "Keep"},
		}}, false)
		if err != nil {
			t.Fatal(err)
		}
	}
	put()
	form := func(path string, values url.Values, auth string, want int) map[string]any {
		t.Helper()
		res := performFormRequest(h, "/api/v1/media/cache/"+path, auth, values)
		return decodeCacheReply(t, res, want)
	}
	command := func(cmd string, fields map[string]string, auth string, want int) map[string]any {
		t.Helper()
		body, err := json.Marshal(map[string]any{"cmd": cmd, "data": fields})
		if err != nil {
			t.Fatal(err)
		}
		return decodeCacheReply(t, nativeJSONRequest(h, "POST", "/do", auth, string(body)), want)
	}
	user := performFormRequest(h, "/api/v1/user/manage", token, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"strong-password"}, "pris": {"探索"}})
	if user.Code != 200 {
		t.Fatal(user.Body.String())
	}
	viewer := loginForTest(t, h, "viewer", "strong-password")
	form("clear", nil, viewer, 403)
	command("clear_tmdb_cache", nil, viewer, 403)
	form("clear", nil, "", 401)
	command("clear_tmdb_cache", nil, "", 401)
	form("update?key=wrong", url.Values{"title": {"New"}}, token, 400)
	form("delete?cache_key=keep", nil, token, 400)
	result := form("update", url.Values{"key": {key}, "title": {"Form title"}}, token, 200)
	if result["code"] != 0.0 || result["success"] != true || result["message"] != "" || len(result["data"].(map[string]any)) != 0 {
		t.Fatal(result)
	}
	getTitle := func(k string) string {
		t.Helper()
		e, err := recognitioncache.Lookup(t.Context(), db, k, false)
		if err != nil {
			t.Fatal(err)
		}
		return e.Field("title")
	}
	if getTitle(key) != "Form title" {
		t.Fatal("form did not update cache")
	}
	result = command("modify_tmdb_cache", map[string]string{"key": key, "title": "Command title"}, token, 200)
	if result["code"] != 0.0 || len(result) != 1 || getTitle(key) != "Command title" {
		t.Fatal(result)
	}
	// Multipart clients and URL-encoded clients use the same original field names.
	var body bytes.Buffer
	multipartBody := multipart.NewWriter(&body)
	if err := multipartBody.WriteField("cache_key", key); err != nil {
		t.Fatal(err)
	}
	if err := multipartBody.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/v1/media/cache/delete", &body)
	req.Header.Set("Authorization", token)
	req.Header.Set("Content-Type", multipartBody.FormDataContentType())
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	if result = decodeCacheReply(t, res, 200); result["success"] != true || getTitle(key) != "" || getTitle(other) != "Keep" {
		t.Fatal(result)
	}
	result = form("update", url.Values{"key": {key}, "title": {"Absent"}}, token, 200)
	if result["code"] != 1.0 || result["success"] != false || result["message"] != "缓存条目已不存在" {
		t.Fatal(result)
	}
	if result = command("modify_tmdb_cache", map[string]string{"key": key, "title": "Absent"}, token, 200); result["code"] != 1.0 || result["msg"] != "缓存条目已不存在" {
		t.Fatal(result)
	}
	if result = command("delete_tmdb_cache", map[string]string{"cache_key": key}, token, 200); result["code"] != 0.0 {
		t.Fatal(result)
	}
	form("clear", nil, token, 200)
	if getTitle(other) != "" {
		t.Fatal("clear did not remove cache entries")
	}
	put()
	command("clear_tmdb_cache", nil, token, 200)
	if getTitle(other) != "" || getTitle(key) != "" {
		t.Fatal("command did not clear")
	}
}

func decodeCacheReply(t *testing.T, res *httptest.ResponseRecorder, want int) map[string]any {
	t.Helper()
	var reply map[string]any
	if res.Code != want || json.Unmarshal(res.Body.Bytes(), &reply) != nil {
		t.Fatalf("HTTP %d: %s", res.Code, res.Body.String())
	}
	return reply
}
