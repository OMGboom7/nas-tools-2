package httpserver

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestDownloadSettingPageSharesProfilesAndDefaultWithWorkers(t *testing.T) {
	client := downloaderconfig.Downloader{Name: "Fixture client", Type: "qbittorrent", Config: `{"password":"private-value"}`, DownloadDir: `[{"save_path":"/default"}]`}
	h, token, path := nativeServicesFixture(t, "", &client, nil)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO DOWNLOADER(ID,NAME,TYPE,CONFIG,DOWNLOAD_DIR) VALUES(20,'Fixture 2','transmission','{}','[{"save_path":"/two"},{"save_path":"/one"},{"save_path":"/one"}]')`)
	post := func(cmd, data, auth string, status int) map[string]any {
		t.Helper()
		r := nativeJSONRequest(h, "POST", "/do", auth, `{"cmd":"`+cmd+`","data":`+data+`}`)
		var out map[string]any
		if r.Code != status || json.Unmarshal(r.Body.Bytes(), &out) != nil || strings.Contains(r.Body.String(), "private-value") {
			t.Fatal(cmd, r.Code, r.Body.String())
		}
		return out
	}
	cli := func(cmd, data string) map[string]any {
		t.Helper()
		var buf bytes.Buffer
		if err := DownloadSettingsCommand(t.Context(), filepath.Join(filepath.Dir(path), "config.yaml"), cmd, strings.NewReader(data), &buf); err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := json.Unmarshal(buf.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	post("get_download_setting", "{}", "", 401)
	performFormRequest(h, "/api/v1/user/manage", token, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"fixture-pass"}, "pris": {"下载管理"}})
	viewer := loginForTest(t, h, "viewer", "fixture-pass")
	for _, cmd := range []string{"update_download_setting", "delete_download_setting", "default_download_setting"} {
		post(cmd, `{"sid":1}`, viewer, 403)
	}
	out := post("update_download_setting", `{"sid":"","name":"Draft","downloader":20,"tags":"A;B","is_paused":true,"ratio_limit":"1.15","upload_limit":8.9,"seeding_time_limit":"12.2"}`, token, 200)
	if out["code"] != 0.0 || out["id"] != 1.0 {
		t.Fatal(out)
	}
	row := cli("get_download_setting", `{"sid":"1"}`)["data"].(map[string]any)
	if row["ratio_limit"] != 1.15 || row["upload_limit"] != 8.0 || row["seeding_time_limit"] != 12.0 || row["downloader_name"] != "Fixture 2" || row["is_paused"] != 1.0 {
		t.Fatal(row)
	}
	out = post("set_system_config", `{"key":"DefaultDownloadSetting","value":1}`, token, 200)
	if out["code"] != 0.0 || cli("get_default_download_setting", "{}")["id"] != "1" {
		t.Fatal(out)
	}
	exec(`INSERT INTO CONFIG_SITE(ID,NAME,NOTE) VALUES(31,'Fixture','{"download_setting":-1}')`)
	for _, c := range []struct{ data, want string }{
		{"{}", `["/one","/two"]`}, {`{"site":"Fixture"}`, `["/default"]`}, {`{"site":"Fixture","sid":1}`, `["/one","/two"]`}, {`{"sid":"45"}`, `[]`},
	} {
		r := post("get_download_dirs", c.data, viewer, 200)
		raw, _ := json.Marshal(r["paths"])
		if string(raw) != c.want || r["code"] != 0.0 {
			t.Fatal(c, r)
		}
	}
	out = post("get_download_setting", "{}", viewer, 200)
	if out["defaultId"] != "1" || len(out["data"].([]any)) != 2 {
		t.Fatal(out)
	}
	if out := post("update_download_setting", `{"sid":1,"name":"Bad","ratio_limit":"1e99"}`, token, 200); out["code"] == 0.0 {
		t.Fatal(out)
	}
	exec(`CREATE TRIGGER reject_profile_default BEFORE UPDATE OF VALUE ON SYSTEM_DICT WHEN OLD.KEY='DefaultDownloadSetting' BEGIN SELECT RAISE(ABORT,'fixture'); END`)
	if r := cli("delete_download_setting", `{"sid":1}`); r["code"] == 0.0 {
		t.Fatal(r)
	}
	if cli("get_default_download_setting", "{}")["id"] != "1" {
		t.Fatal("delete/default rollback failed")
	}
	exec(`DROP TRIGGER reject_profile_default`)
	if r := performFormRequest(h, "/api/v1/download/config/delete", token, url.Values{"sid": {"1"}}); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	out = cli("get_download_setting", "{}")
	if out["defaultId"] != "-1" || len(out["data"].([]any)) != 1 {
		t.Fatal(out)
	}
	if r := post("delete_download_setting", `{"sid":1}`, token, 200); r["code"] != 0.0 {
		t.Fatal(r)
	}
	if r := post("set_system_config", `{"key":"DefaultDownloadSetting","value":1}`, token, 200); r["code"] == 0.0 {
		t.Fatal(r)
	}
	exec(`UPDATE SYSTEM_DICT SET VALUE='99' WHERE KEY='DefaultDownloadSetting'`)
	if cli("get_default_download_setting", "{}")["id"] != "-1" {
		t.Fatal("stale default")
	}
	if out := post("get_download_dirs", "{}", token, 200); out["paths"].([]any)[0] != "/default" {
		t.Fatal(out)
	}
}
