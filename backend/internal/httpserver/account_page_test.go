package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func TestAccountPagePermissionsAndSessionLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("app: {login_user: admin, login_password: fixture-password}\nsecurity: {api_key: account-test-key}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{ApplicationConfigPath: path, DisableLegacy: true}
	handler, err := newHandler(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	post := func(token, action string, data map[string]any, status int) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"cmd": action, "data": data})
		r := nativeJSONRequest(handler, "POST", "/do", token, string(body))
		if r.Code != status {
			t.Fatalf("%s returned %d: %s", action, r.Code, r.Body)
		}
		var result map[string]any
		if err := json.Unmarshal(r.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	cli := func(action string, fields map[string]any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(fields)
		var out bytes.Buffer
		if err := AccountPageCommand(context.Background(), path, action, bytes.NewReader(body), &out); err != nil {
			t.Fatal(err)
		}
		var result map[string]any
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	admin := loginForTest(t, handler, "admin", "fixture-password")
	add := map[string]any{"oper": "add", "name": "viewer", "password": "fixture-account", "pris": []string{"我的媒体库"}}
	post(admin, "user_manager", add, 200)
	first := post(admin, "get_users", nil, 200)["result"].([]any)[0].(map[string]any)
	viewer := loginForTest(t, handler, "viewer", "fixture-account")
	for _, action := range []string{"get_users", "user_manager"} {
		post(viewer, action, map[string]any{"actor": "admin"}, 403)
	}
	if menus := post(viewer, "get_user_menus", nil, 200)["menus"].([]any); len(menus) != 1 || menus[0].(map[string]any)["name"] != "我的媒体库" {
		t.Fatal(menus)
	}
	if menus := post(viewer, "get_top_menus", nil, 200)["menus"].([]any); len(menus) != 10 {
		t.Fatal(menus)
	}
	post(viewer, "auth_user_level", nil, 200)
	post(admin, "user_manager", map[string]any{"oper": "unknown", "name": "viewer"}, 400)
	post(admin, "user_manager", map[string]any{"oper": "del", "name": "admin"}, 400)
	post(admin, "user_manager", map[string]any{"oper": "del", "name": "viewer", "id": first["accountId"]}, 200)
	add["pris"] = ""
	post(admin, "user_manager", add, 200)
	post(admin, "user_manager", map[string]any{"oper": "del", "name": "viewer", "id": first["accountId"]}, 404)
	post(viewer, "get_user_menus", nil, 401)
	if r := cli("lookup", map[string]any{"id": first["accountId"]}); r["code"] == float64(0) {
		t.Fatal("retired account still visible")
	}
	second := cli("login", map[string]any{"name": "viewer", "password": "fixture-account"})["data"].(map[string]any)["token"].(string)
	if menus := post(second, "get_user_menus", nil, 200)["menus"].([]any); len(menus) != 0 {
		t.Fatal(menus)
	}
	post(second, "logout", nil, 200)
	handler, err = newHandler(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	post(second, "auth_user_level", nil, 401)
	if r := cli("identify", map[string]any{"token": second}); r["code"] == float64(0) {
		t.Fatal("revoked session accepted by helper")
	}
	fresh := loginForTest(t, handler, "viewer", "fixture-account")
	post(fresh, "auth_user_level", nil, 200)
	lookup := cli("lookup", map[string]any{"name": "viewer"})
	b, _ := json.Marshal(lookup)
	if strings.Contains(string(b), "password") || strings.Contains(string(b), "scrypt") {
		t.Fatal("password exposed in lookup")
	}
}
