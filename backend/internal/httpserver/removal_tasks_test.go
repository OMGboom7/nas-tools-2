package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/database"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
)

func TestAutomaticRemovalLegacyFormsPreviewAndVerifiedActions(t *testing.T) {
	for _, action := range []int{1, 2, 3} {
		t.Run(strconv.Itoa(action), func(t *testing.T) {
			id := strings.Repeat("a", 40)
			held := false
			gone := false
			calls := 0
			mode := strconv.Itoa(action)
			fake := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/api/v2/auth/login":
					return jsonResponse(req, "Ok."), nil
				case "/api/v2/app/version":
					return jsonResponse(req, "v5.2.1"), nil
				case "/api/v2/torrents/info":
					state := "uploading"
					if held {
						state = "stoppedUP"
					}
					if gone {
						return jsonResponse(req, "[]"), nil
					}
					return jsonResponse(req, fmt.Sprintf(`[{"hash":%q,"name":"Example","size":55,"added_on":1000,"completion_on":1005,"state":%q,"save_path":"/fixture","tags":"NASTOOL, ok","category":"tv","tracker":"https://pt.example.org/announce/private","uploaded":5,"ratio":3}]`, id, state)), nil
				case "/api/v2/torrents/stop", "/api/v2/torrents/delete":
					if e := req.ParseForm(); e != nil || req.Form.Get("hashes") != id {
						t.Fatal(req.Form, e)
					}
					if action == 1 {
						if !strings.HasSuffix(req.URL.Path, "/stop") {
							t.Fatal("wrong action")
						}
						held = true
					} else {
						if req.Form.Get("deleteFiles") != strconv.FormatBool(action == 3) {
							t.Fatal("wrong file scope", req.Form)
						}
						gone = true
					}
					calls++
					return jsonResponse(req, "Ok."), nil
				default:
					t.Fatalf("unexpected remote request %s", req.URL.Path)
					return nil, nil
				}
			})
			client := downloaderconfig.Downloader{Name: "fixture", Enabled: 1, Type: "qbittorrent", Config: `{"host":"qb.example.test"}`}
			h, token, path := nativeServicesFixture(t, "", &client, fake)
			if e := database.PrepareApplicationDatabases(filepath.Dir(path)); e != nil {
				t.Fatal(e)
			}
			base := "/api/v1/torrentremover/task/"
			fields := url.Values{"name": {"A"}, "action": {mode}, "interval": {"1"}, "enabled": {"0"}, "samedata": {"0"}, "onlynastool": {"1"}, "downloader": {strconv.FormatInt(client.ID, 10)}, "qb_category": {"tv"}, "tags": {"ok"}, "ratio": {"1.2"}}
			form := func(op string, f url.Values, status int) map[string]any {
				t.Helper()
				return decodeCacheReply(t, performFormRequest(h, base+op, token, f), status)
			}
			if res := form("update", fields, 200); res["success"] != true {
				t.Fatal(res)
			}
			if res := form("list", nil, 200); len(res["data"].(map[string]any)["detail"].(map[string]any)) != 1 {
				t.Fatal(res)
			}
			tid := "1"
			info := func() map[string]any {
				return form("info", url.Values{"tid": {tid}}, 200)["data"].(map[string]any)["detail"].(map[string]any)
			}
			if info()["action"] != float64(action) {
				t.Fatal(info())
			}
			fields.Set("tid", tid)
			fields.Set("qb_state", "invalid")
			if res := form("update", fields, 200); res["success"] != false {
				t.Fatal(res)
			}
			fields.Del("qb_state")
			fields.Set("name", "Edited")
			if res := form("update", fields, 200); res["success"] != true || info()["name"] != "Edited" {
				t.Fatal(res)
			}
			cmd := func(op string, m map[string]any) map[string]any {
				t.Helper()
				b, _ := json.Marshal(map[string]any{"cmd": op, "data": m})
				return decodeCacheReply(t, nativeJSONRequest(h, "POST", "/do", token, string(b)), 200)
			}
			preview := cmd(previewRemoval, map[string]any{"tid": tid, "review": ""})
			if preview["code"] != 0.0 || len(preview["data"].([]any)) != 1 || strings.Contains(fmt.Sprint(preview), "announce/private") || calls != 0 {
				t.Fatal(preview, calls)
			}
			if res := cmd(executeRemoval, map[string]any{"tid": tid, "review": "stale"}); res["code"] != 1.0 || calls != 0 {
				t.Fatal(res, calls)
			}
			if res := cmd(executeRemoval, map[string]any{"tid": tid, "review": preview["review"]}); res["code"] != 0.0 || calls != 1 {
				t.Fatal(res, calls)
			}
			if res := cmd(executeRemoval, map[string]any{"tid": tid}); res["code"] != 0.0 || calls != 1 {
				t.Fatal(res, calls)
			}
			db, e := sql.Open("sqlite", path)
			if e != nil {
				t.Fatal(e)
			}
			defer db.Close()
			var receipts, notices int
			if e = db.QueryRow("SELECT count(*) FROM GO_AUTO_REMOVE_INTENT WHERE STATE='notified'").Scan(&receipts); e != nil || receipts != 1 {
				t.Fatal(e, receipts)
			}
			if e = db.QueryRow("SELECT count(*) FROM GO_BUSINESS_EVENTS WHERE KIND='auto_remove_torrents'").Scan(&notices); e != nil || notices != 1 {
				t.Fatal(e, notices)
			}
			if res := form("delete", url.Values{"tid": {tid}}, 200); res["success"] != true || len(info()) != 0 {
				t.Fatal(res)
			}
		})
	}
}

func TestRemovalTimerClaimsOnceAndSkipsChangedRule(t *testing.T) {
	dir := t.TempDir()
	if e := database.PrepareApplicationDatabases(dir); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(dir, "user.db")
	s := subscriptionService{databasePath: path}
	db, e := s.openNativeSubscriptionWriteDatabase()
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if _, e = db.Exec(removalTimerSchema); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("INSERT INTO TORRENT_REMOVE_TASK(ID,NAME,INTERVAL,ENABLED,CONFIG) VALUES(1,'demo',1,1,'{}'),(2,'off',1,0,'{\"ratio\":1}')"); e != nil {
		t.Fatal(e)
	}
	tick := func(now int64, want int) {
		t.Helper()
		tasks, e := dueRemovalTasks(t.Context(), db, now)
		if e != nil || len(tasks) != want {
			t.Fatal(now, tasks, e)
		}
	}
	tick(100, 0)
	db.Exec("UPDATE TORRENT_REMOVE_TASK SET CONFIG='{\"ratio\":1}' WHERE ID=1")
	tick(105, 0)
	tick(164, 0)
	tick(165, 1)
	tick(165, 0)
	tick(400, 0)
	db.Exec("UPDATE TORRENT_REMOVE_TASK SET INTERVAL=2 WHERE ID=1")
	tick(420, 0)
	tick(539, 0)
	tick(540, 1)
	db.Exec("DELETE FROM TORRENT_REMOVE_TASK WHERE ID=1")
	tick(800, 0)
}

func TestRemovalAmbiguousMutationRecoveredWithoutReissue(t *testing.T) {
	item := downloaderconfig.Downloader{Name: "fixture", Enabled: 1, Type: "qbittorrent", Config: `{"host":"qb.fixture"}`}
	id := strings.Repeat("b", 40)
	present := true
	mutation := 0
	fake := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/v2/auth/login":
			return jsonResponse(r, "Ok."), nil
		case "/api/v2/torrents/info":
			if !present {
				return jsonResponse(r, "[]"), nil
			}
			return jsonResponse(r, fmt.Sprintf(`[{"hash":%q,"name":"test","size":20,"added_on":1,"completion_on":0,"state":"uploading","save_path":"/fixture","tags":"","category":"","tracker":"","uploaded":0,"ratio":0}]`, id)), nil
		case "/api/v2/torrents/delete":
			mutation++
			return nil, errors.New("lost response")
		default:
			t.Fatal(r.URL)
			return nil, nil
		}
	})
	_, _, path := nativeServicesFixture(t, "", &item, fake)
	dir := filepath.Dir(path)
	if e := database.PrepareApplicationDatabases(dir); e != nil {
		t.Fatal(e)
	}
	cfg := filepath.Join(dir, "config.yaml")
	db, e := sql.Open("sqlite", path)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if _, e = db.Exec("INSERT INTO TORRENT_REMOVE_TASK(ID,NAME,ACTION,DOWNLOADER,CONFIG) VALUES(1,'test',2,?,'{\"tags\":[]}')", item.ID); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 2; i++ {
		_, e = removalRuntime(t.Context(), cfg, executeRemoval, map[string]any{"tid": "1"}, fake)
		if e == nil || mutation != 1 {
			t.Fatal(i, e, mutation)
		}
	}
	db.Exec("DELETE FROM TORRENT_REMOVE_TASK")
	present = false
	if e = recoverRemovalIntents(context.Background(), db, cfg, fake); e != nil {
		t.Fatal(e)
	}
	var state string
	if e = db.QueryRow("SELECT STATE FROM GO_AUTO_REMOVE_INTENT").Scan(&state); e != nil || state != "notified" || mutation != 1 {
		t.Fatal(state, mutation, e)
	}
}
