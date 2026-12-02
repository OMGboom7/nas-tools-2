package httpserver

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/database"
)

func TestBrushManagementUpgradesRowsAndKeepsHistoryScoped(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("pt:\n  force_enable_brush: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := database.PrepareApplicationDatabases(dir); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO CONFIG_SITE(ID,NAME,PRI,RSSURL,NOTE,COOKIE) VALUES(1,'fixture','10','https://fixture.test/feed','{"ua":"fixture-agent"}','cookie'),(2,'first','1','https://other.test/feed',NULL,NULL);
 INSERT INTO DOWNLOADER(ID,NAME) VALUES(8,'fixture downloader');
 INSERT INTO SITE_BRUSH_TASK(ID,NAME,SITE,INTEVAL,DOWNLOADER,STATE,RSS_RULE,REMOVE_RULE,DOWNLOAD_COUNT) VALUES(1,'existing','1','05','8','Y','{''hr'': None}','{}',12),(22,'priority','2','10','8','N','{}','{}',0);
 INSERT INTO SITE_BRUSH_TORRENTS(TASK_ID,TORRENT_NAME,TORRENT_SIZE,DOWNLOAD_ID) VALUES('1','tracked','1073741824','active'),('1','old','2048','0'),('22','keep','1','active')`)
	if err != nil {
		t.Fatal(err)
	}
	run := func(action, body string) map[string]any {
		t.Helper()
		var out bytes.Buffer
		if err := BrushTasksCommand(t.Context(), path, action, strings.NewReader(body), &out); err != nil {
			t.Fatal(action, err)
		}
		if action == "brushtask_list" && !strings.Contains(out.String(), `"tasks":{"22":`) {
			t.Fatal("lost site priority order", out.String())
		}
		var result map[string]any
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	rows := run("brushtask_list", "{}")["tasks"].(map[string]any)
	row := rows["1"].(map[string]any)
	if row["total_size"] != 1.0 || row["ua"] != "fixture-agent" || row["site_url"] != "https://fixture.test" || row["rss_url"] != "https://fixture.test/feed" || row["downloader_name"] != "fixture downloader" {
		t.Fatal(row)
	}
	if run("brushtask_enable", "{}")["isBeyondOneMonth"] != true {
		t.Fatal("override")
	}
	input := `{"brushtask_id":1,"brushtask_name":"edit","brushtask_site":"1","brushtask_downloader":"8","brushtask_interval":"15 1 * * mon","brushtask_state":"S","brushtask_include":"a'\\d+","brushtask_sendmessage":"N","brushtask_transfer":"Y","brushtask_dlcount":12}`
	run("add_brushtask", input)
	row = run("brushtask_detail", `{"id":"1"}`)["task"].(map[string]any)
	rules := row["rss_rule"].(map[string]any)
	if rules["include"] != `a'\d+` || rules["dlcount"] != 12.0 || rules["hr"] != nil || row["transfer"] != true || row["sendmessage"] != false || row["download_count"] != 12.0 {
		t.Fatal(row)
	}
	if err := BrushTasksCommand(t.Context(), path, "update_brushtask_state", strings.NewReader(`{"state":"Y","ids":[1,"bad"]}`), new(bytes.Buffer)); err == nil {
		t.Fatal("invalid bulk ID accepted")
	}
	if run("brushtask_detail", `{"id":1}`)["task"].(map[string]any)["state"] != "S" {
		t.Fatal("partial bulk update")
	}
	run("update_brushtask_state", `{"state":"Y","ids":[1]}`)
	id := run("add_brushtask", strings.Replace(input, `"brushtask_id":1,`, "", 1))["id"]
	if id == nil || id == 1.0 {
		t.Fatal(id)
	}
	if len(run("list_brushtask_torrents", `{"id":"1"}`)["data"].([]any)) != 2 {
		t.Fatal("history")
	}
	run("del_brushtask", `{"id":1}`)
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM SITE_BRUSH_TORRENTS").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestBrushReactScheduleEditsOnlyCurrentFields(t *testing.T) {
	f := newSubscriptionRunFixture(t)
	if err := database.PrepareApplicationDatabases(filepath.Dir(f.path)); err != nil {
		t.Fatal(err)
	}
	_, err := f.db.Exec(`INSERT INTO SITE_BRUSH_TASK(ID,NAME,STATE,INTEVAL,RSSURL,REMOVE_RULE,DOWNLOAD_COUNT) VALUES(995,'demo','Y','5','secret-feed','preserve',7)`)
	if err != nil {
		t.Fatal(err)
	}
	list := nativeJSONRequest(f.handler, "GET", "/api/v1/brush-tasks", f.token, "")
	if list.Code != 200 || strings.Contains(list.Body.String(), "secret-feed") {
		t.Fatal(list.Code, list.Body.String())
	}
	body := `{"interval":"2 3 * * fri","state":"S","previousState":"Y","previousInterval":"5"}`
	for i, want := range []int{200, 409} {
		res := nativeJSONRequest(f.handler, "PATCH", "/api/v1/brush-tasks/995/schedule", f.token, body)
		if res.Code != want {
			t.Fatal(i, res.Code, res.Body.String())
		}
	}
	var rules string
	var count int
	if err = f.db.QueryRow("SELECT REMOVE_RULE,DOWNLOAD_COUNT FROM SITE_BRUSH_TASK WHERE ID=995 AND STATE='S'").Scan(&rules, &count); err != nil || rules != "preserve" || count != 7 {
		t.Fatal(rules, count, err)
	}
	res := nativeJSONRequest(f.handler, "GET", "/api/v1/brush-tasks", "", "")
	if res.Code != 401 {
		t.Fatal(res.Code)
	}
}

func TestBrushEditorCreatesOnceAndProjectsOnlyTaskHistory(t *testing.T) {
	f := newSubscriptionRunFixture(t)
	if err := database.PrepareApplicationDatabases(filepath.Dir(f.path)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO CONFIG_SITE(ID,NAME,INCLUDE,RSSURL,COOKIE) VALUES(712,'Eligible','S','secret-feed','secret-cookie'),(713,'Excluded','S','','secret-cookie'); INSERT INTO DOWNLOADER(ID,NAME,CONFIG) VALUES(714,'Client','secret-client')`); err != nil {
		t.Fatal(err)
	}
	const base = "/api/v1/brush-tasks"
	const body = `{"key":"0123456789abcdeffedcba9876543210","fields":{"site":"712","downloader":"714","name":"Editor","state":"N","interval":"3 1 * * mon","torrent_size":"bw#1,20","seedtime":"gt#8","free_ddl_delete":"Y","frac_before_range":"0,10","frac_before_percent":"1,0.5"}}`
	check := func(method, path, body string, status int) string {
		t.Helper()
		res := nativeJSONRequest(f.handler, method, base+path, f.token, body)
		if res.Code != status {
			t.Fatal(method, path, res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	check("POST", "", body, 403)
	if err := config.NewStore(f.path).Update(map[string]any{"pt.force_enable_brush": true}); err != nil {
		t.Fatal(err)
	}
	options := check("GET", "/options", "", 200)
	if !strings.Contains(options, "Eligible") || strings.Contains(options, "Excluded") || strings.Contains(options, "secret-") {
		t.Fatal(options)
	}
	check("POST", "", strings.Replace(body, "712", "713", 1), 409)
	check("POST", "", strings.Replace(body, "1,0.5", "0.5", 1), 400)
	check("POST", "", strings.Replace(body, "bw#1,20", "bw#20,1", 1), 400)
	result := check("POST", "", body, 200)
	if replay := check("POST", "", body, 200); result != replay {
		t.Fatal(replay)
	}
	check("POST", "", strings.Replace(body, "Editor", "Edited", 1), 409)
	var id string
	var rss, remove, fraction, ddl string
	if err := f.db.QueryRow("SELECT ID,RSS_RULE,REMOVE_RULE,FRACTION_RULE,BRUSHTASK_FREE_DDL_DELETE FROM SITE_BRUSH_TASK WHERE NAME='Editor'").Scan(&id, &rss, &remove, &fraction, &ddl); err != nil || !strings.Contains(rss, "bw#1,20") || !strings.Contains(remove, "gt#8") || !strings.Contains(fraction, "1,0.5") || ddl != "Y" {
		t.Fatal(id, rss, remove, fraction, ddl, err)
	}
	history := "/" + id + "/history"
	if res := check("GET", history, "", 200); !strings.Contains(res, `"data":[]`) {
		t.Fatal(res)
	}
	if _, err := f.db.Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<301) INSERT INTO SITE_BRUSH_TORRENTS(TASK_ID,TORRENT_NAME,TORRENT_SIZE,DOWNLOAD_ID,ENCLOSURE,LST_MOD_DATE) SELECT ?,printf('row-%03d',x),'1024',CASE x WHEN 301 THEN '0' ELSE 'secret-download-id' END,'secret-enclosure','2026-12-02' FROM n`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("INSERT INTO SITE_BRUSH_TORRENTS(TASK_ID,TORRENT_NAME) VALUES('99999','foreign')"); err != nil {
		t.Fatal(err)
	}
	data := check("GET", history, "", 200)
	var reply struct {
		Data []struct{ Name, State, Size string }
	}
	if err := json.Unmarshal([]byte(data), &reply); err != nil || len(reply.Data) != 300 || reply.Data[0].Name != "row-301" || reply.Data[0].State != "removed" || reply.Data[299].Name != "row-002" || reply.Data[0].Size != "1.0K" || strings.Contains(data, "secret-") || strings.Contains(data, "foreign") {
		t.Fatalf("history len=%d err=%v", len(reply.Data), err)
	}
	check("GET", "/99999/history", "", 404)
}
