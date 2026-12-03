//go:build linux || darwin

package httpserver

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/database"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/notificationconfig"
)

func TestChatAutoRemovalRestartPreservesRulesAndDataScope(t *testing.T) {
	ctx := t.Context()
	id, other := strings.Repeat("a", 40), strings.Repeat("b", 40)
	present := true
	var deletions []string
	fake := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != "qb.fixture" {
			t.Fatalf("unexpected remote %s", r.URL.Hostname())
		}
		switch r.URL.Path {
		case "/api/v2/auth/login":
			return jsonResponse(r, "Ok."), nil
		case "/api/v2/torrents/info":
			row := func(hash, tags string) string {
				return fmt.Sprintf(`{"hash":%q,"name":%q,"size":80,"added_on":1,"completion_on":2,"state":"uploading","save_path":"/fixture","tags":%q,"category":"tv","tracker":"","uploaded":0,"ratio":2}`, hash, hash, tags)
			}
			rows := []string{row(other, "unmanaged")}
			if present {
				rows = append(rows, row(id, "NASTOOL"))
			}
			return jsonResponse(r, "["+strings.Join(rows, ",")+"]"), nil
		case "/api/v2/torrents/delete":
			if err := r.ParseForm(); err != nil || r.Form.Get("hashes") != id || !present {
				t.Fatalf("unexpected delete %v, %v", r.Form, err)
			}
			deletions = append(deletions, r.Form.Get("deleteFiles"))
			present = false
			return jsonResponse(r, "Ok."), nil
		}
		t.Fatalf("unexpected downloader action %s", r.URL.Path)
		return nil, nil
	})
	client := downloaderconfig.Downloader{Name: "fixture", Enabled: 1, Type: "qbittorrent", Config: `{"host":"qb.fixture"}`}
	_, _, path := nativeServicesFixture(t, "", &client, fake)
	dir := filepath.Dir(path)
	if err := database.PrepareApplicationDatabases(dir); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	count := func(query string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(query).Scan(&n); err != nil || n != want {
			t.Fatal(query, n, want, err)
		}
	}
	var runner *rssRunAPI
	var h http.Handler
	start := func() {
		t.Helper()
		h, err = buildHandler(config.Config{ApplicationConfigPath: filepath.Join(dir, "config.yaml"), DisableLegacy: true}, fake, &runner)
		if err != nil {
			t.Fatal(err)
		}
	}
	start()
	// Configure rules after the first-start legacy database migration.
	exec(`INSERT INTO TORRENT_REMOVE_TASK(ID,NAME,ACTION,DOWNLOADER,ENABLED,INTERVAL,ONLY_NASTOOL,CONFIG) VALUES
		(1,'active',2,?,1,60,1,'{"ratio":1}'),(2,'edited',2,?,1,60,0,'{"ratio":1}'),
		(3,'disabled',3,?,0,60,0,'{"ratio":1}'),(4,'manual only',3,?,1,0,0,'{"ratio":1}')`, client.ID, client.ID, client.ID, client.ID)
	key := bytes.Repeat([]byte("k"), 32)
	options, _ := json.Marshal(map[string]string{"corpid": "fixture-corp", "encodingAESKey": base64.RawStdEncoding.EncodeToString(key), "token": "fixture-wechat", "adminUser": "owner"})
	if _, err := runner.siteSignin.channels.Save(ctx, notificationconfig.Channel{Name: "WeCom", Type: "wechat", Config: string(options), Enabled: 1, Interactive: 1, Switches: "[]"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runner.siteSignin.remoteControl(ctx); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Unix()
	menu := func(user string, ts int64, want int) {
		t.Helper()
		path, body := encryptedWechatMenu(t, key, strconv.FormatInt(ts, 10), user, "_0_1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	tick := func() {
		t.Helper()
		if err := chatJobs["/ptr"].tick(ctx, runner.siteSignin); err != nil {
			t.Fatal(err)
		}
	}
	menu("guest", stamp, 403)
	menu("owner", stamp, 200)
	menu("owner", stamp+1, 200) // Coalesce another authorized request.
	count("SELECT count(*) FROM GO_CHAT_REMOVAL_RULES", 2)
	exec("UPDATE TORRENT_REMOVE_TASK SET ACTION=3 WHERE ID=2")
	exec("UPDATE TORRENT_REMOVE_TASK SET ENABLED=1 WHERE ID=3")
	start()
	tick()
	if strings.Join(deletions, ",") != "false" {
		t.Fatal(deletions)
	}
	count("SELECT count(*) FROM GO_AUTO_REMOVE_INTENT WHERE ACTION=2 AND STATE='notified'", 1)
	count("SELECT count(*) FROM GO_BUSINESS_EVENTS WHERE KIND='chat_auto_remove_result' AND BODY LIKE '%因配置变更跳过 1 项%'", 1)
	count("SELECT count(*) FROM GO_BUSINESS_EVENTS WHERE KIND='auto_remove_torrents'", 1)
	present = true
	menu("owner", stamp, 200)
	tick()
	if !present || len(deletions) != 1 {
		t.Fatal("replay touched the repopulated inventory")
	}

	exec("UPDATE TORRENT_REMOVE_TASK SET ENABLED=0 WHERE ID IN (2,3)")
	menu("owner", stamp+2, 200)
	exec("UPDATE DOWNLOADER SET CONFIG=? WHERE ID=?", `{"host":"different.fixture"}`, client.ID)
	tick()
	if !present || len(deletions) != 1 {
		t.Fatal("queued request used changed downloader configuration")
	}
	count("SELECT count(*) FROM GO_CHAT_REMOVALS WHERE STATE='finished'", 2)
}
