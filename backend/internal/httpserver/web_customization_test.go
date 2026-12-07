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

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

func TestWebCustomizationMigrationAndAuthorization(t *testing.T) {
	h, admin, dbPath := nativeServicesFixture(t, "", nil, nil)
	ctx := t.Context()
	store, err := systemconfig.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	path := filepath.Join(filepath.Dir(dbPath), "config.yaml")
	if err := store.Set(ctx, webScriptKey, `{"css":"body { color: blue }","javascript":"/* 旧版 */"}`); err != nil {
		t.Fatal(err)
	}
	if r := performFormRequest(h, "/api/v1/user/manage", admin, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"strong-password"}}); r.Code != 200 {
		t.Fatal(r.Code)
	}
	viewer := loginForTest(t, h, "viewer", "strong-password")
	const endpoint = "/api/v1/config/web-customization"
	pure, err := New(config.Config{ApplicationConfigPath: path, DisableLegacy: true})
	if err != nil {
		t.Fatal(err)
	}
	request := func(h http.Handler, method, path, token, body string, want int) string {
		t.Helper()
		r := nativeJSONRequest(h, method, path, token, body)
		if r.Code != want {
			t.Fatalf("%s %s returned %d: %s", method, path, r.Code, r.Body.String())
		}
		return r.Body.String()
	}
	for _, handler := range []http.Handler{h, pure} {
		request(handler, "GET", endpoint+"/active", "", "", 401)
		request(handler, "GET", endpoint, viewer, "", 403)
		request(handler, "PUT", endpoint, viewer, "{}", 403)
		request(handler, "POST", "/do", viewer, `{"cmd":"save_user_script","data":{}}`, 403)
		active := request(handler, "GET", endpoint+"/active", viewer, "", 200)
		if strings.Contains(active, "旧版") || strings.Contains(active, "blue") {
			t.Fatal("served unpublished text")
		}
	}
	edit := request(pure, "GET", endpoint, admin, "", 200)
	var reply struct{ Data webScriptState }
	if json.Unmarshal([]byte(edit), &reply) != nil || reply.Data.Active || reply.Data.JavaScript != "/* 旧版 */" {
		t.Fatal(edit)
	}
	body, _ := json.Marshal(reply.Data)
	request(pure, "PUT", endpoint, admin, string(body), 200)
	if !strings.Contains(request(h, "GET", endpoint+"/active", viewer, "", 200), "旧版") {
		t.Fatal("published script missing")
	}
	// Old forms and the read-only CLI see the same text and revision.
	request(h, "POST", "/do", admin, `{"cmd":"save_user_script","data":{"css":"","javascript":"/* 第二版 */"}}`, 200)
	request(pure, "PUT", endpoint, admin, string(body), 409)
	var out bytes.Buffer
	if err := SystemSettingCommand(ctx, path, "web-active", strings.NewReader("{}"), &out); err != nil || !strings.Contains(out.String(), "第二版") {
		t.Fatal(err, out.String())
	}
	// An outside change to the legacy row does not inherit publication.
	if err := store.Set(ctx, webScriptKey, `{"css":"different","javascript":"changed"}`); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(request(pure, "GET", endpoint+"/active", admin, "", 200), "changed") {
		t.Fatal("outside change executed")
	}
	request(h, "POST", "/do", admin, `{"cmd":"set_system_config","data":{"key":"CustomScript","value":{"css":"alternate"}}}`, 200)
	if !strings.Contains(request(pure, "GET", endpoint+"/active", viewer, "", 200), "alternate") {
		t.Fatal("generic admin save missing")
	}
	for _, invalid := range []string{`{}`, `{"css":false}`, `{"css":"","javascript":""}{}`, `null`} {
		request(pure, "PUT", endpoint, admin, invalid, 400)
	}
	request(h, "POST", "/do", admin, `{"cmd":"save_user_script","data":{"css":"`+strings.Repeat("a", 300<<10)+`"}}`, 200)
	request(h, "POST", "/do", admin, `{"cmd":"save_user_script","data":{"css":"`+strings.Repeat("a", webScriptLimit+1)+`"}}`, 400)
	request(h, "POST", "/do", admin, `{"cmd":"save_user_script","data":{}}`, 200)
	active := request(pure, "GET", endpoint+"/active", viewer, "", 200)
	if !strings.Contains(active, `"css":""`) || !strings.Contains(active, `"javascript":""`) {
		t.Fatal(active)
	}
}

func TestWebCustomizationPublishIsAtomic(t *testing.T) {
	_, _, path := nativeServicesFixture(t, "", nil, nil)
	store, err := systemconfig.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Set(t.Context(), webScriptKey, `{"css":"original"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TRIGGER refuse_revision BEFORE INSERT ON SYSTEM_DICT WHEN NEW.KEY='GoWebCustomizationRevision' BEGIN SELECT RAISE(ABORT,'fixture'); END"); err != nil {
		t.Fatal(err)
	}
	style := "new"
	if _, failure := saveWebCustomization(t.Context(), store, webScriptEdit{CSS: &style}); failure == nil {
		t.Fatal("reported a partial save")
	}
	state, err := readWebCustomization(t.Context(), store, true)
	if err != nil || state.Active || state.CSS != "original" {
		t.Fatal(state, err)
	}
}
