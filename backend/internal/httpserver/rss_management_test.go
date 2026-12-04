package httpserver

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/database"
)

func TestClassicRSSManagement(t *testing.T) {
	h, admin, path := nativeServicesFixture(t, "", nil, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected network request: %s", r.URL.Host)
		return nil, nil
	}))
	if err := database.PrepareApplicationDatabases(filepath.Dir(path)); err != nil {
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
	check := func(q, want string) {
		t.Helper()
		var got string
		if err := db.QueryRow(q).Scan(&got); err != nil || got != want {
			t.Fatal(q, got, want, err)
		}
	}
	exec(`INSERT INTO CONFIG_USER_RSS(ID,NAME,ADDRESS,PARSER,USES,INTERVAL,STATE,DOWNLOAD_SETTING,PROCESS_COUNT,NOTE) VALUES(199,'Old','https://fixture.invalid/feed','3','S','60','1','','8','{"save_path":"/stored","proxy":true,"custom":"retain"}');
	INSERT INTO USERRSS_TASK_HISTORY(TASK_ID,TITLE,DOWNLOADER,DATE) VALUES('199','Title','fixture','2026-12-04')`)
	call := func(token, cmd string, data any, status, code int) map[string]any {
		t.Helper()
		b, err := json.Marshal(map[string]any{"cmd": cmd, "data": data})
		if err != nil {
			t.Fatal(err)
		}
		w := nativeJSONRequest(h, "POST", "/do", token, string(b))
		var reply map[string]any
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply["code"] != float64(code) {
			t.Fatalf("%s %d %s", cmd, w.Code, w.Body.String())
		}
		return reply
	}
	if w := performFormRequest(h, "/api/v1/user/manage", admin, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"fixture-pass"}, "pris": {""}}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	viewer := loginForTest(t, h, "viewer", "fixture-pass")
	for cmd := range rssManagementPaths {
		call("", cmd, nil, 401, 401)
		call(viewer, cmd, nil, 403, 403)
	}
	old := call(admin, "get_userrss_task", map[string]any{"id": "199"}, 200, 0)["detail"].(map[string]any)
	if old["uses"] != "R" || old["counter"] != "8" || old["save_path"] != "/stored" || old["proxy"] != true || len(old["parser"].([]any)) != 1 {
		t.Fatal(old)
	}
	call(admin, "update_rssparser", map[string]any{"name": "Fixture parser", "type": "XML", "format": `{"list":"//item"}`, "params": "x=1"}, 200, 0)
	var parserID int64
	if err := db.QueryRow("SELECT ID FROM CONFIG_RSS_PARSER WHERE NAME='Fixture parser'").Scan(&parserID); err != nil {
		t.Fatal(err)
	}
	parser := map[string]any{"id": parserID}
	call(admin, "get_rssparser", parser, 200, 0)
	exec(`UPDATE CONFIG_RSS_PARSER SET NOTE='keep' WHERE NAME='Fixture parser'`)
	call(admin, "update_rssparser", map[string]any{"id": parserID, "name": "Changed", "type": "JSON", "format": `{"list":"$.items"}`}, 200, 0)
	check("SELECT NOTE FROM CONFIG_RSS_PARSER WHERE NAME='Changed'", "keep")
	task := map[string]any{"id": 199, "name": "Edited", "state": false, "proxy": true, "uses": "R", "interval": "*/5 * * * *", "download_setting": "-1", "address_parser": map[string]string{"address_10": "third", "parser_10": "9", "address_2": "first", "parser_2": "3"}, "sites": map[string]any{"rss_sites": []string{"My site"}, "search_sites": []string{}}}
	call(admin, "update_userrss_task", task, 200, 0)
	check(`SELECT ADDRESS || PARSER FROM CONFIG_USER_RSS WHERE ID=199`, `["first","third"]["3","9"]`)
	check(`SELECT STATE||':'||PROCESS_COUNT||':'||json_extract(NOTE,'$.custom') FROM CONFIG_USER_RSS WHERE ID=199`, "N:8:retain")
	call(admin, "check_userrss_task", map[string]any{"ids": []int{199, 9999}, "flag": "enable"}, 200, 1)
	check("SELECT STATE FROM CONFIG_USER_RSS WHERE ID=199", "N")
	call(admin, "check_userrss_task", map[string]any{"ids": []int{}, "flag": "enable"}, 200, 0)
	check("SELECT STATE FROM CONFIG_USER_RSS WHERE ID=199", "Y")
	task["address_parser"] = map[string]any{"address_1": "first", "parser_2": "9"}
	call(admin, "update_userrss_task", task, 400, 400)
	call(admin, "list_rss_history", map[string]any{"id": 199}, 200, 0)
	input := map[string]any{"taskid": 199, "articles": []map[string]string{{"title": "Fixture", "year": "2026", "enclosure": "https://fixture.invalid/1"}}, "flag": "set_finished"}
	call(admin, "rss_articles_check", input, 200, 0)
	input["flag"] = "set_unfinish"
	call(admin, "rss_articles_check", input, 200, 0)
	var out bytes.Buffer
	if err := RSSManagementCommand(t.Context(), filepath.Join(filepath.Dir(path), "config.yaml"), "get_userrss_task", strings.NewReader(`{"id":199}`), &out); err != nil || !strings.Contains(out.String(), `"name":"Edited"`) {
		t.Fatal(err, out.String())
	}
	call(admin, "delete_userrss_task", map[string]any{"id": 199}, 200, 0)
	call(admin, "delete_rssparser", parser, 200, 0)
	if got := call(admin, "get_userrss_task", map[string]any{"id": 199}, 200, 0)["detail"].(map[string]any); len(got) != 0 {
		t.Fatal(got)
	}
}
