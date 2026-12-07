package httpserver

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func TestSystemPreferencesShareLegacyValuesAndDetectChangedEdits(t *testing.T) {
	h, token, dbPath := nativeServicesFixture(t, "", nil, nil)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	read := func(key string) string {
		t.Helper()
		w := nativeJSONRequest(h, "GET", "/api/v1/config/preferences/"+key, token, "")
		var p struct{ Data struct{ Raw string } }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return p.Data.Raw
	}
	post := func(key, value string) {
		t.Helper()
		r := nativeJSONRequest(h, "POST", "/do", token, `{"cmd":"set_system_config","data":{"key":"`+key+`","value":`+value+`}}`)
		if r.Code != 200 || !strings.Contains(r.Body.String(), `"code":0`) {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	post("DefaultRssSettingMOV", `{"future":9007199254740993,"pix":"4K","search_sites":["A"]}`)
	key := "DefaultRssSettingMOV"
	endpoint := "/api/v1/config/preferences/" + key
	original := read(key)
	patch, _ := json.Marshal(map[string]any{"expected": original, "patch": map[string]string{"pix": "1080p"}})
	w := nativeJSONRequest(h, "PUT", endpoint, token, string(patch))
	if w.Code != 200 || !strings.Contains(read(key), `"future":9007199254740993`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = nativeJSONRequest(h, "PUT", endpoint, token, string(patch)); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	post("SyncLibrary", `[]`)
	post("UserIndexerSites", `["abc"]`)
	form := performFormRequest(h, "/api/v1/config/set", token, url.Values{"key": {"SyncLibrary"}, "value": {`["3"]`}})
	if form.Code != 200 || read("SyncLibrary") != `["3"]` {
		t.Fatal(form.Code, form.Body.String())
	}
	for _, key := range []string{"GoAutoSub", "plugin.Test", "go.iyuu.generation", "UserInstalledPlugins"} {
		res := nativeJSONRequest(h, "POST", "/do", token, `{"cmd":"set_system_config","data":{"key":"`+key+`","value":true}}`)
		if !strings.Contains(res.Body.String(), `"code":1`) {
			t.Fatal(key, res.Body.String())
		}
	}
	api := "/api/v1/config/preferences/"
	if w = nativeJSONRequest(h, "GET", api+"CookieUserInfo", token, ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
	if w = nativeJSONRequest(h, "GET", endpoint, "", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	performFormRequest(h, "/api/v1/user/manage", token, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"viewer-pass"}, "pris": {"服务"}})
	viewer := loginForTest(t, h, "viewer", "viewer-pass")
	for _, method := range []string{"GET", "PUT"} {
		if w = nativeJSONRequest(h, method, endpoint, viewer, string(patch)); w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
	if w = nativeJSONRequest(h, "POST", "/do", viewer, `{"cmd":"set_system_config","data":{"key":"SyncLibrary","value":["1"]}}`); w.Code != 403 {
		t.Fatal(w.Code)
	}

	// The old Python settings adapter and both Go servers use the same on-disk representation.
	cfg := filepath.Join(filepath.Dir(dbPath), "config.yaml")
	run := func(action, body string) string {
		t.Helper()
		var out strings.Builder
		if err := SystemSettingCommand(t.Context(), cfg, action, strings.NewReader(body), &out); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out.String())
	}
	if got := run("read", `{"key":"SyncLibrary"}`); got != `["3"]` {
		t.Fatal(got)
	}
	if got := run("store", `{"key":"GoExternalPluginCatalog","value":{"a":"b"}}`); got != `{"code":0}` {
		t.Fatal(got)
	}
	if _, err := db.Exec(`INSERT INTO SYSTEM_DICT(TYPE,KEY,VALUE) VALUES('Other','SyncLibrary','other-type'),('SystemConfig','NullRow',NULL),('SystemConfig','Plain','123')`); err != nil {
		t.Fatal(err)
	}
	all := run("list", "{}")
	if strings.Contains(all, "other-type") || !strings.Contains(all, `"NullRow":null`) || !strings.Contains(all, `"Plain":"123"`) || !strings.Contains(all, `"future":9007199254740993`) {
		t.Fatal(all)
	}
	pure, err := New(config.Config{ApplicationConfigPath: cfg, DisableLegacy: true})
	if err != nil {
		t.Fatal(err)
	}
	newToken := loginForTest(t, pure, "admin", "password")
	w = nativeJSONRequest(pure, http.MethodPost, "/do", newToken, `{"cmd":"get_default_rss_setting","data":{"mtype":"MOV"}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"pix":"1080p"`) || !strings.Contains(w.Body.String(), `9007199254740993`) {
		t.Fatal(w.Code, w.Body.String())
	}
}
