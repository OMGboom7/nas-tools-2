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
)

func TestDownloaderPageSharesConfigurationWithWorkers(t *testing.T) {
	calls := 0
	h, admin, path := nativeServicesFixture(t, "", nil, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Host != "aria.local:6800" || req.URL.Path != "/jsonrpc" {
			t.Fatalf("unexpected destination %s", req.URL)
		}
		return jsonResponse(req, `{"jsonrpc":"2.0","id":"nastool-check","result":{"version":"1.37.0"}}`), nil
	}))
	post := func(cmd, data, auth string, status int) map[string]any {
		t.Helper()
		r := nativeJSONRequest(h, "POST", "/do", auth, `{"cmd":"`+cmd+`","data":`+data+`}`)
		var out map[string]any
		if r.Code != status || json.Unmarshal(r.Body.Bytes(), &out) != nil {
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
		var out map[string]any
		if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	performFormRequest(h, "/api/v1/user/manage", admin, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"fixture-pass"}, "pris": {"下载管理"}})
	viewer := loginForTest(t, h, "viewer", "fixture-pass")
	for cmd := range downloaderPagePaths {
		post(cmd, "{}", "", 401)
		post(cmd, "{}", viewer, 403)
	}
	post("set_system_config", `{"key":"DefaultDownloader","value":1}`, viewer, 403)
	draft := `{"name":"Fixture","type":"aria2","config":{"host":"aria.local","port":6800},"enabled":true,"transfer":0,"only_nastool":"0","download_dir":[{"save_path":"/fixture"}],"rmt_mode":"link"}`
	if result := post("test_downloader", draft, admin, 200); result["code"] != 0.0 || calls != 1 {
		t.Fatal(result, calls)
	}
	if len(cli("get_downloaders", "{}")["detail"].(map[string]any)) != 0 {
		t.Fatal("draft persisted")
	}
	if result := post("update_downloader", draft, admin, 200); result["id"] != 1.0 {
		t.Fatal(result)
	}
	if result := post("set_system_config", `{"key":"DefaultDownloader","value":1}`, admin, 200); result["code"] != 0.0 {
		t.Fatal(result)
	}
	if result := post("check_downloader", `{"did":"1","flag":"transfer","checked":true}`, admin, 200); result["code"] != 0.0 {
		t.Fatal(result)
	}
	row := cli("get_downloaders", `{"did":1}`)["detail"].(map[string]any)
	if row["is_default"] != true || row["transfer"] != 1.0 || row["rmt_mode_name"] != "硬链接" || cli("get_default_downloader", "{}")["id"] != "1" {
		t.Fatal(row)
	}
	for _, data := range []string{`{}`, `{"did":-1}`, `{"did":true}`} {
		// A boolean is never a valid identifier.
		if result := post("del_downloader", data, admin, 200); result["code"] == 0.0 {
			t.Fatal("accepted invalid delete", data)
		}
	}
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
	exec(`CREATE TRIGGER prevent_default_delete BEFORE DELETE ON SYSTEM_DICT WHEN OLD.KEY='DefaultDownloader' BEGIN SELECT RAISE(ABORT,'fixture'); END`)
	if result := post("del_downloader", `{"did":1}`, admin, 200); result["code"] == 0.0 {
		t.Fatal("accepted failed deletion")
	}
	if cli("get_default_downloader", "{}")["id"] != "1" {
		t.Fatal("missing rollback")
	}
	exec("DROP TRIGGER prevent_default_delete")
	if result := cli("del_downloader", `{"did":1}`); result["code"] != 0.0 {
		t.Fatal(result)
	}
	if cli("get_default_downloader", "{}")["id"] != "" || post("get_downloaders", `{"did":1}`, admin, 200)["detail"] != nil {
		t.Fatal("default or client survived deletion")
	}
}
