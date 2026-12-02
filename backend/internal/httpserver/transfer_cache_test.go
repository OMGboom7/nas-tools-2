package httpserver

import (
	"context"
	"database/sql"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func TestTransferCacheRoutesAndPermissions(t *testing.T) {
	h, token, path := nativeServicesFixture(t, "", nil, nil)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS TRANSFER_BLACKLIST(ID INTEGER PRIMARY KEY,PATH TEXT); INSERT INTO TRANSFER_BLACKLIST(PATH) VALUES('x')`); err != nil {
		t.Fatal(err)
	}
	const route = "/api/v1/organization/cache/empty"
	created := performFormRequest(h, "/api/v1/user/manage", token, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"strong-password"}, "pris": {"媒体整理"}})
	if created.Code != 200 {
		t.Fatal(created.Body.String())
	}
	viewer := loginForTest(t, h, "viewer", "strong-password")
	for _, tc := range []struct {
		user string
		want int
	}{{"", 401}, {"invalid", 401}, {viewer, 403}} {
		for _, p := range []string{route, "/do"} {
			w := nativeJSONRequest(h, "POST", p, tc.user, `{"cmd":"truncate_blacklist","data":{}}`)
			if w.Code != tc.want {
				t.Fatal(p, w.Code, w.Body.String())
			}
		}
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM TRANSFER_BLACKLIST").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	w := performFormRequest(h, route, token, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	standalone, err := newHandler(config.Config{ApplicationConfigPath: filepath.Join(filepath.Dir(path), "config.yaml"), DisableLegacy: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	w = nativeJSONRequest(standalone, "POST", "/do", token, `{"cmd":"truncate_blacklist","data":{}}`)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"code":0}` {
		t.Fatal(w.Code, w.Body.String())
	}
	w = nativeJSONRequest(standalone, "POST", "/do", token, `{"cmd":"truncate_transfer_history","data":{}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"result":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestTransferCacheSuppressesRecognizedSyncUntilCleared(t *testing.T) {
	f, src, _, _, _ := organizationCopyFixture(t)
	if _, err := f.db.Exec(`CREATE TABLE CONFIG_SYNC_PATHS(ID INTEGER PRIMARY KEY,SOURCE TEXT,DEST TEXT,UNKNOWN TEXT,MODE TEXT,COMPATIBILITY INTEGER,RENAME INTEGER,ENABLED INTEGER,NOTE TEXT,LOCATING INTEGER);INSERT INTO CONFIG_SYNC_PATHS VALUES(7,?,'','','复制',1,1,1,NULL,1);
	CREATE TABLE TRANSFER_BLACKLIST(ID INTEGER PRIMARY KEY, PATH TEXT)`, src); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("INSERT INTO TRANSFER_BLACKLIST(PATH) VALUES(?)", filepath.Join(src, "Movie.2026.1080p.mkv")); err != nil {
		t.Fatal(err)
	}
	api := monitorRebuild(t, f)
	record := mustMonitorSync(t, api)
	plans, failed := api.recognizedSyncPlans(context.Background(), record, ".", "admin")
	if failed != nil || len(plans) != 0 {
		t.Fatal(len(plans), failed)
	}
	if w := performFormRequest(f.handler, "/api/v1/organization/cache/empty", f.token, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	plans, failed = api.recognizedSyncPlans(context.Background(), record, ".", "admin")
	if failed != nil || len(plans) != 1 || len(plans[0].definition.Entries) != 2 {
		t.Fatal(len(plans), failed)
	}
}
