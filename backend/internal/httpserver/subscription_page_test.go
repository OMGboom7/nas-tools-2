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

func TestSubscriptionPageWrites(t *testing.T) {
	calls := 0
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != "tmdb.test" || r.URL.Path != "/3/tv/80" {
			t.Fatalf("unexpected upstream %s", r.URL)
		}
		calls++
		return jsonResponse(r, `{"id":80,"name":"Series","first_air_date":"2025-01-01","seasons":[{"season_number":1,"episode_count":4},{"season_number":2,"episode_count":6},{"season_number":3,"episode_count":7}]}`), nil
	})
	h, token, db, cfg := refreshFixture(t, transport)
	settings, err := systemconfig.Open(filepath.Join(filepath.Dir(cfg), "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	if err := settings.Set(t.Context(), "DefaultRssSettingTV", `{"pix":"4K"}`); err != nil {
		t.Fatal(err)
	}
	call := func(cmd, payload string, code int) map[string]any {
		t.Helper()
		w := nativeJSONRequest(h, "POST", "/do", token, `{"cmd":"`+cmd+`","data":`+payload+`}`)
		var result map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result["code"] != float64(code) {
			t.Fatal(w.Code, w.Body.String())
		}
		return result
	}
	check := func(query string, want string) {
		t.Helper()
		var got string
		if err := db.QueryRow(query).Scan(&got); err != nil || got != want {
			t.Fatal(query, got, want, err)
		}
	}
	result := call("add_rss_media", `{"page":"tv","name":"Series","type":"电视剧","mediaid":80,"season":[1,"S02"],"rss_sites":["A,B"],"total_ep":100,"fuzzy_match":false}`, 0)
	if result["rssid"] != float64(2) || result["page"] != "tv" || calls != 1 {
		t.Fatal(result)
	}
	check(`SELECT GROUP_CONCAT(SEASON||':'||TOTAL||':'||FILTER_PIX||':'||RSS_SITES,';') FROM (SELECT * FROM RSS_TVS ORDER BY ID)`, `S01:4:4K:["A,B"];S02:6:4K:["A,B"]`)
	call("add_rss_media", `{"name":"Series","type":"TV","mediaid":80,"season":[3,1]}`, 9)
	check(`SELECT COUNT(*) FROM RSS_TVS`, "2")
	check(`SELECT COUNT(*) FROM GO_BUSINESS_EVENTS WHERE KIND='rss_added'`, "2")
	call("add_rss_media", `{"name":"Gone","type":"TV","fuzzy_match":true,"rssid":999}`, 1)
	call("remove_rss_media", `{"type":"TV","rssid":1,"season":[1,2]}`, 1)
	if _, err := db.Exec(`UPDATE RSS_TVS SET SEASON='01' WHERE ID=1; INSERT INTO RSS_TV_EPISODES(RSSID,EPISODES) VALUES('1','2'),('2','4')`); err != nil {
		t.Fatal(err)
	}
	call("remove_rss_media", `{"type":"TV","name":"Series","tmdbid":80,"season":"S01"}`, 0)
	check(`SELECT GROUP_CONCAT(RSSID) FROM RSS_TV_EPISODES`, "2")
	call("remove_rss_media", `{"type":"TV","rssid":1}`, 0)
	check(`SELECT GROUP_CONCAT(ID) FROM RSS_TVS`, "2")
	w := nativeJSONRequest(h, "POST", "/api/v1/subscriptions", token, `{"name":"React","type":"TV","fuzzyMatch":true,"seasons":["S01","S02"]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = nativeJSONRequest(h, "POST", "/api/v1/subscriptions", token, `{"name":"React","type":"TV","fuzzyMatch":true,"seasons":["3","2"]}`)
	if w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	check(`SELECT COUNT(*) FROM RSS_TVS WHERE NAME='React'`, "2")
	// The standalone tool and the old plugin callbacks use the full media dictionary.
	err = withMediaCatalog(cfg, func(api mediaTitleCatalog) error {
		api.service.client.Transport = transport
		base := subscriptionUpsertRequest{Name: "Series", Type: "TV", MediaID: "80", Season: "1"}
		metadata, err := api.service.fetchNativeSubscriptionMetadata(t.Context(), base)
		if err != nil {
			return err
		}
		row, err := api.subscriptionEventMedia(t.Context(), base, metadata)
		if err != nil {
			return err
		}
		if text(row["tmdb_id"]) != "80" || row["type"] != "电视剧" || row["year"] != "2025" || row["total_episodes"] != 4 || !reflect.DeepEqual(row["season"], []int{1}) {
			t.Fatal(row)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := SubscriptionPageCommand(t.Context(), cfg, "", "add_rss_media", strings.NewReader(`{"name":"Legacy","type":"TV","fuzzy_match":1,"in_form":"manual","season":[1,2]}`), &out); err != nil {
		t.Fatal(err)
	}
	var receipt struct {
		Code   int
		Events []map[string]any
	}
	if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || receipt.Code != 0 || len(receipt.Events) != 2 || receipt.Events[0]["rssid"] == receipt.Events[1]["rssid"] {
		t.Fatal(out.String(), err)
	}
	media := receipt.Events[1]["media"].(map[string]any)
	if media["type"] != "电视剧" || !reflect.DeepEqual(media["season"], []any{float64(2)}) || media["title"] != "Legacy" {
		t.Fatal(media)
	}
	check(`SELECT COUNT(*) FROM RSS_TVS WHERE NAME='Legacy' AND COALESCE(FILTER_PIX,'')=''`, "2")
	out.Reset()
	if err := SubscriptionPageCommand(t.Context(), cfg, "", "refresh-metadata", strings.NewReader("{}"), &out); err != nil || !strings.Contains(out.String(), `"skipped":5`) {
		t.Fatal(out.String(), err)
	}
}
