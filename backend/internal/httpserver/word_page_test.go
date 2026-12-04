package httpserver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func TestClassicWordPageAndRecognition(t *testing.T) {
	h, admin, db := nativeServicesFixture(t, "", nil, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "tmdb.fixture" && r.URL.Path == "/3/tv/321" && r.URL.Query().Get("api_key") == "fixture-key" {
			return jsonResponse(r, `{"id":321,"name":"Fixture TV","first_air_date":"2026-01-01","number_of_seasons":2}`), nil
		}
		t.Fatalf("unexpected upstream %s", r.URL.Host)
		return nil, nil
	}))
	call := func(token, cmd string, data any, status, code int) map[string]any {
		t.Helper()
		b, err := json.Marshal(map[string]any{"cmd": cmd, "data": data})
		if err != nil {
			t.Fatal(err)
		}
		w := nativeJSONRequest(h, "POST", "/do", token, string(b))
		var out map[string]any
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &out) != nil || out["code"] != float64(code) {
			t.Fatal(cmd, w.Code, w.Body.String())
		}
		return out
	}
	for cmd := range wordPageActions {
		call("", cmd, nil, 401, 401)
	}
	if w := performFormRequest(h, "/api/v1/user/manage", admin, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"strong-password"}, "pris": {""}}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	viewer := loginForTest(t, h, "viewer", "strong-password")
	call(viewer, "get_customwords", nil, 200, 0)
	call(viewer, "delete_custom_words", map[string]any{"ids_info": []string{}}, 403, 403)
	if err := config.NewStore(filepath.Join(filepath.Dir(db), "config.yaml")).Update(map[string]any{"app.rmt_tmdbkey": "fixture-key", "app.tmdb_domain": "tmdb.fixture"}); err != nil {
		t.Fatal(err)
	}
	call(admin, "add_custom_word_group", map[string]any{"tmdb_type": "tv", "tmdb_id": "321"}, 200, 0)
	groups := call(viewer, "get_customwords", nil, 200, 0)["result"].([]any)
	group := groups[1].(map[string]any)
	if group["name"] != "Fixture TV (2026)" || group["seasons"] != float64(2) {
		t.Fatal(group)
	}
	call(admin, "delete_custom_word_group", map[string]any{"gid": group["id"]}, 200, 0)
	word := map[string]any{"id": "", "gid": -1, "group_type": "1", "type": "2", "new_replaced": "Source", "new_replace": "Film", "new_help": "备注@@@@@@保留", "enabled": "1", "regex": 0}
	call(admin, "add_or_edit_custom_word", word, 200, 0)
	call(admin, "add_or_edit_custom_word", word, 200, 1)
	id := map[string]any{"wid": 1}
	selected := map[string]any{"ids_info": []string{"-1_1"}}
	process := func(want string) {
		t.Helper()
		var buf bytes.Buffer
		err := WordPageCommand(t.Context(), filepath.Join(filepath.Dir(db), "config.yaml"), "process", bytes.NewBufferString(`{"title":"Source.2026","subtitle":"Source.2026"}`), &buf)
		if err != nil {
			t.Fatal(err)
		}
		var out struct{ Title, Subtitle struct{ Title string } }
		if json.Unmarshal(buf.Bytes(), &out) != nil || out.Title.Title != want || out.Subtitle.Title != want {
			t.Fatal(buf.String())
		}
	}
	process("Film.2026")
	call(admin, "delete_custom_words", map[string]any{"ids_info": []string{"-1_1", "23_1"}}, 404, 404)
	call(admin, "check_custom_words", map[string]any{"flag": "disable", "ids_info": []string{"-1_1", "23_1"}}, 404, 404)
	if got := call(admin, "get_custom_word", id, 200, 0)["data"].(map[string]any); got["enabled"] != float64(1) {
		t.Fatal(got)
	}
	call(admin, "check_custom_words", map[string]any{"flag": "disable", "ids_info": []string{}}, 200, 0)
	process("Source.2026")
	share := call(viewer, "export_custom_words", map[string]any{"ids_info": "-1_1", "note": "注@@@@@@释"}, 200, 0)["string"]
	selection := map[string]any{"import_code": share, "ids_info": []string{"-1_1"}}
	if got := call(viewer, "analyse_import_custom_words_code", selection, 200, 0)["note_string"]; got != "注@@@@@@释" {
		t.Fatal(got)
	}
	call(viewer, "import_custom_words", selection, 403, 403)
	call(admin, "delete_custom_words", selected, 200, 0)
	call(admin, "import_custom_words", selection, 200, 0)
	process("Film.2026")
	call(admin, "delete_custom_words", map[string]any{"ids_info": []string{}}, 200, 0)
	process("Source.2026")
}
