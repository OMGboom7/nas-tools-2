package httpserver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func TestClassicMediaCategoryPolicy(t *testing.T) {
	h, token, db := nativeServicesFixture(t, "media:\n  category: existing\n", nil, nil)
	dir := filepath.Dir(db)
	path := filepath.Join(dir, "existing.yaml")
	const original = "# local comment\nbase: &common\n  国内:\n    production_countries: 'CN'\n  其他:\nmovie: *common\ntv: {}\n"
	if err := os.WriteFile(path, []byte(original), 0640); err != nil {
		t.Fatal(err)
	}
	call := func(cmd string, in map[string]any, who string, status, code int) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"cmd": cmd, "data": in})
		r := nativeJSONRequest(h, "POST", "/do", who, string(raw))
		var out map[string]any
		if json.Unmarshal(r.Body.Bytes(), &out) != nil || r.Code != status || out["code"] != float64(code) {
			t.Fatalf("%s: %d %.300s", cmd, r.Code, r.Body.String())
		}
		return out
	}
	get := map[string]any{"category_name": "existing"}
	call("get_categories", nil, "", 401, 401)
	p := performFormRequest(h, "/api/v1/user/manage", token, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"viewer-password"}, "pris": {""}})
	if p.Code != 200 {
		t.Fatal(p.Body.String())
	}
	viewer := loginForTest(t, h, "viewer", "viewer-password")
	result := call("get_categories", map[string]any{"type": "电影", "id": 3, "value": "国内"}, viewer, 200, 0)
	if names := result["category"].([]any); len(names) != 2 || names[0] != "国内" || result["id"] != float64(3) || result["value"] != "国内" {
		t.Fatal(result)
	}
	call("get_category_config", get, viewer, 403, 403)
	call("update_category_config", map[string]any{"config": ""}, viewer, 403, 403)
	prev := call("get_category_config", get, token, 200, 0)
	if prev["text"] != original {
		t.Fatal(prev)
	}
	call("update_category_config", map[string]any{"config": "movie: []"}, token, 200, 1)
	if got, _ := os.ReadFile(path); string(got) != original {
		t.Fatal("invalid input changed original")
	}
	newText := "movie:\n  收藏:\n#" + strings.Repeat("x", 270000) + "\n"
	call("update_category_config", map[string]any{"config": newText, "category_name": "existing", "revision": prev["revision"]}, token, 200, 0)
	call("update_category_config", map[string]any{"config": original, "revision": prev["revision"]}, token, 200, 1)
	if got, _ := os.ReadFile(path); string(got) != newText {
		t.Fatal("unexpected saved bytes")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0640 {
		t.Fatal("mode changed")
	}
	var out bytes.Buffer
	if err := MediaCategoryCommand(t.Context(), filepath.Join(dir, "config.yaml"), "", "match", strings.NewReader(`{"type":"电影","info":{"id":1}}`), &out); err != nil || !strings.Contains(out.String(), "收藏") {
		t.Fatal(out.String(), err)
	}
	for _, name := range []string{"", "../config", "config", "CONFIG"} {
		call("get_category_config", map[string]any{"category_name": name}, token, 200, 1)
	}
	if err := os.Symlink(path, filepath.Join(dir, "link.yaml")); err != nil {
		t.Fatal(err)
	}
	call("get_category_config", map[string]any{"category_name": "link"}, token, 200, 1)
	call("update_category_config", map[string]any{"config": ""}, token, 200, 0)
	if r := performFormRequest(h, "/api/v1/media/category/list", token, url.Values{"type": {"电影"}}); r.Code != 200 || !strings.Contains(r.Body.String(), `"category":[]`) {
		t.Fatal(r.Body.String())
	}
	if r := nativeJSONRequest(h, http.MethodGet, "/api/v1/media/category/current", viewer, ""); r.Code != 403 {
		t.Fatal(r.Code)
	}
}

func TestCategoryStrategySelectionAndFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.yaml")
	template := filepath.Join(t.TempDir(), "template.yaml")
	const content = "tv:\n  初始:\n"
	if err := os.WriteFile(path, []byte("media: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(template, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	api := mediaCategoryAPI{config: config.NewStore(path), configPath: path, defaultPath: template}
	name := "新策略"
	if _, err := api.policyAction(t.Context(), "select", categoryInput{Name: &name}); err != nil {
		t.Fatal(err)
	}
	got, err := api.policyAction(t.Context(), "current", categoryInput{})
	if err != nil || got["text"] != content || got["category_name"] != name {
		t.Fatal(got, err)
	}
	empty := ""
	if _, err := api.policyAction(t.Context(), "select", categoryInput{Name: &empty}); err != nil {
		t.Fatal(err)
	}
	if _, err := api.policyAction(t.Context(), "update_category_config", categoryInput{Name: &name, Content: &empty}); err == nil {
		t.Fatal("stale writer overwrote inactive policy")
	}
	if saved, _ := os.ReadFile(filepath.Join(dir, name+".yaml")); string(saved) != content {
		t.Fatal("switch lost saved policy")
	}
	if _, err := api.policyPath("MAIN"); err == nil {
		t.Fatal("alternate main config name")
	}
}
