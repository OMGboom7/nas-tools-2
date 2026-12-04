package httpserver

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/database"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

func TestSubscriptionPageClassicAndWorker(t *testing.T) {
	metadataCalls := 0
	h, admin, path := nativeServicesFixture(t, "", nil, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "tmdb.test" || r.URL.Path != "/3/movie/99" {
			t.Fatalf("unexpected upstream %s", r.URL)
		}
		metadataCalls++
		return jsonResponse(r, `{"id":99,"title":"Restored","release_date":"2025-01-01"}`), nil
	}))
	dir := filepath.Dir(path)
	cfg := filepath.Join(dir, "config.yaml")
	if err := database.PrepareApplicationDatabases(dir); err != nil {
		t.Fatal(err)
	}
	if err := config.NewStore(cfg).Update(map[string]any{"app.rmt_tmdbkey": "fixture", "app.tmdb_domain": "tmdb.test"}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO RSS_MOVIES(ID,STATE,NAME,DESC,FILTER_INCLUDE,NOTE) VALUES(3,'R','Film','{"over_edition":"Y","include":"ignored","rss_sites":["Disabled"]}','Keep','{"poster":"p","vote":"7","release_date":"2026-12-04"}');
	INSERT INTO RSS_TVS(ID,STATE,NAME,DESC,SEASON,TOTAL,LACK,FILTER_ORDER) VALUES(3,'D','Series','{"include":"original","total":9,"current":3,"rss_sites":["Inactive","Active"]}','S01',9,2,7);
	INSERT INTO RSS_TV_EPISODES(RSSID,EPISODES) VALUES('3','8,9');
	INSERT INTO RSS_TORRENTS(TORRENT_NAME) VALUES('fixture');
	INSERT INTO RSS_HISTORY(ID,TYPE,NAME,YEAR,TMDBID,FINISH_TIME) VALUES(1,'MOV','Restored','2025','99','2026-12-02'),(2,'TV','Old','2024','98','2026-12-03')`)
	settings, err := systemconfig.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	if err := settings.Set(t.Context(), "DefaultRssSettingMOV", `{"pix":"4K"}`); err != nil {
		t.Fatal(err)
	}
	call := func(token, cmd string, data map[string]any, status, code int) map[string]any {
		t.Helper()
		b, err := json.Marshal(map[string]any{"cmd": cmd, "data": data})
		if err != nil {
			t.Fatal(err)
		}
		w := nativeJSONRequest(h, "POST", "/do", token, string(b))
		var out map[string]any
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &out) != nil || out["code"] != float64(code) {
			t.Fatalf("%s: %d %s", cmd, w.Code, w.Body.String())
		}
		return out
	}
	if w := performFormRequest(h, "/api/v1/user/manage", admin, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"fixture-pass"}, "pris": {""}}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	viewer := loginForTest(t, h, "viewer", "fixture-pass")
	for cmd := range subscriptionPageCommands {
		call("", cmd, nil, 401, 401)
		call(viewer, cmd, nil, 403, 403)
	}
	film := call(admin, "get_movie_rss_list", nil, 200, 0)["result"].(map[string]any)["3"].(map[string]any)
	if film["vote"] != "7" || film["poster"] != "p" || film["release_date"] != "2026-12-04" || film["filter_include"] != "Keep" || film["over_edition"] != true || film["season"] != nil || len(film["rss_sites"].([]any)) != 0 || film["progress"] != nil {
		t.Fatal(film)
	}
	tv := call(admin, "get_tv_rss_list", nil, 200, 0)["result"].(map[string]any)["3"].(map[string]any)
	if tv["name"] != "Series" || tv["filter_include"] != "original" || tv["current_ep"] != float64(3) || tv["total_ep"] != float64(9) {
		t.Fatal(tv)
	}
	worker := func(q string) []map[string]any {
		t.Helper()
		var out bytes.Buffer
		if err := ClassicSubscriptionCommand(t.Context(), cfg, "worker-list", strings.NewReader(q), &out); err != nil {
			t.Fatal(err)
		}
		var rows []map[string]any
		if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if rows := worker(`{"kind":"TV","state":"R"}`); len(rows) != 0 {
		t.Fatal(rows)
	}
	if rows := worker(`{"kind":"TV","id":3,"state":"R","rssSites":["Active"]}`); len(rows) != 1 || rows[0]["progress"] != nil || !reflect.DeepEqual(rows[0]["rss_sites"], []any{"Active"}) {
		t.Fatal(rows)
	}
	rows := worker(`{"kind":"TV","id":3,"progress":true}`)
	if len(rows) != 1 || !reflect.DeepEqual(rows[0]["episodes"], []any{float64(8), float64(9)}) || rows[0]["rank"] != float64(7) {
		t.Fatal(rows)
	}
	stamp := rows[0]["progress"].(map[string]any)["token"]
	exec(`UPDATE RSS_TV_EPISODES SET EPISODES='9'`)
	if worker(`{"kind":"TV","id":3,"progress":true}`)[0]["progress"].(map[string]any)["token"] == stamp {
		t.Fatal("episode update kept stale worker token")
	}
	exec(`INSERT INTO RSS_TV_EPISODES(RSSID,EPISODES) VALUES('3','7')`)
	if rows := worker(`{"kind":"TV","progress":true}`); len(rows) != 0 {
		t.Fatal(rows)
	}
	if got := call(admin, "get_default_rss_setting", map[string]any{"mtype": "MOV"}, 200, 0)["data"].(map[string]any)["pix"]; got != "4K" {
		t.Fatal(got)
	}
	call(admin, "get_default_rss_setting", map[string]any{"mtype": "TV"}, 200, 1)
	all := call(admin, "get_rss_history", nil, 200, 0)["result"].([]any)
	if len(all) != 2 || all[0].(map[string]any)["TYPE"] != "TV" {
		t.Fatal(all)
	}
	movie := map[string]any{"type": "MOV", "rssid": "1"}
	call(admin, "re_rss_history", map[string]any{"type": "TV", "rssid": "1"}, 200, 1)
	call(admin, "re_rss_history", movie, 200, 0)
	call(admin, "re_rss_history", movie, 200, 9)
	if metadataCalls != 2 {
		t.Fatal(metadataCalls)
	}
	call(admin, "truncate_rsshistory", nil, 200, 0)
	var count int
	if err := db.QueryRow(`SELECT (SELECT COUNT(*) FROM RSS_TORRENTS)+(SELECT COUNT(*) FROM RSS_TV_EPISODES)`).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if len(call(admin, "get_rss_history", movie, 200, 0)["result"].([]any)) != 1 {
		t.Fatal("completed history lost")
	}
	call(admin, "delete_rss_history", movie, 200, 0)
	call(admin, "delete_rss_history", movie, 200, 0)
	if got := call(admin, "re_rss_history", movie, 200, 1)["msg"]; got != "订阅历史记录不存在" {
		t.Fatal(got)
	}
	if got := call(admin, "get_rss_history", nil, 200, 0)["result"].([]any); len(got) != 1 || got[0].(map[string]any)["ID"] != float64(2) {
		t.Fatal(got)
	}
}
