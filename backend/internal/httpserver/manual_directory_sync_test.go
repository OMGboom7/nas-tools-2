package httpserver

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/database"
)

func TestManualDirectorySyncREST(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("app: {login_user: fixture, login_password: fixture-password}\nsecurity:\n  api_key: fixture\nmedia: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := database.PrepareNativeUserDatabase(filepath.Join(dir, "user.db")); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i, name := range []string{"direct", "disabled", "recognized"} {
		from, to := filepath.Join(dir, name), filepath.Join(dir, "library-"+name)
		if err := os.Mkdir(from, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(from, "sample.mkv"), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,DEST,MODE,RENAME,ENABLED) VALUES(?,?,?,?,?,?)", i+1, from, to, []string{"复制", "copy", "copy"}[i], i == 2, i != 1); err != nil {
			t.Fatal(err)
		}
	}
	var forwarded atomic.Int32
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		forwarded.Add(1)
		if r.URL.Path != "/api/v1/sync/run" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatal(r.URL)
		}
		return jsonResponse(r, `{"legacy":true}`), nil
	})
	var mixedRuntime, pureRuntime *rssRunAPI
	mixed, err := buildHandler(config.Config{ApplicationConfigPath: path, LegacyBackendURL: "http://legacy.invalid"}, transport, &mixedRuntime)
	if err != nil {
		t.Fatal(err)
	}
	pure, err := buildHandler(config.Config{ApplicationConfigPath: path, DisableLegacy: true}, transport, &pureRuntime)
	if err != nil {
		t.Fatal(err)
	}
	call := func(h http.Handler, method, url, auth string, status int, body string) {
		t.Helper()
		r := httptest.NewRequest(method, url, nil)
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status || !strings.Contains(w.Body.String(), body) {
			t.Fatalf("%s %s: %d %s", method, url, w.Code, w.Body.String())
		}
	}
	wait := func(runtime *rssRunAPI) {
		runtime.mediaSync.manualJobs.mu.Lock()
		runtime.mediaSync.manualJobs.mu.Unlock()
	}
	all := "/api/v1/sync/run"
	one := "/api/v1/sync/directory/run"
	for _, h := range []http.Handler{mixed, pure} {
		call(h, "GET", all, "", 401, "API Key")
		call(h, "HEAD", all, "fixture", 405, "GET")
		call(h, "GET", one+"?sid=0", "fixture", 400, "编号")
		call(h, "GET", one+"?sid=x", "fixture", 400, "编号")
	}
	call(pure, "GET", all, "fixture", 501, "重命名")
	call(mixed, "GET", all, "Bearer fixture", 200, "legacy")
	if _, err := os.Stat(filepath.Join(dir, "library-direct", "sample.mkv")); !os.IsNotExist(err) {
		t.Fatal("mixed selection partially executed", err)
	}
	call(pure, "GET", one+"?apikey=fixture&sid=2", "", 200, "执行成功")
	wait(pureRuntime)
	if b, err := os.ReadFile(filepath.Join(dir, "library-disabled", "sample.mkv")); err != nil || string(b) != "disabled" {
		t.Fatal(string(b), err)
	}
	if _, err := db.Exec("UPDATE CONFIG_SYNC_PATHS SET ENABLED=0 WHERE ID=3"); err != nil {
		t.Fatal(err)
	}
	call(mixed, "GET", all, "fixture", 200, `"item":"sync"`)
	wait(mixedRuntime)
	call(pure, "GET", all, "fixture", 200, "服务已启动")
	wait(pureRuntime)
	if b, err := os.ReadFile(filepath.Join(dir, "library-direct", "sample.mkv")); err != nil || string(b) != "direct" {
		t.Fatal(string(b), err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM SYNC_HISTORY").Scan(&count); err != nil || count != 2 || forwarded.Load() != 1 {
		t.Fatal(count, forwarded.Load(), err)
	}
}
