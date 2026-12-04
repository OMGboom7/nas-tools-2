package httpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/notificationconfig"
)

func TestClassicNotificationPage(t *testing.T) {
	var delivered []string
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "hook.fixture" {
			t.Fatalf("unexpected destination %s", r.URL.Host)
		}
		delivered = append(delivered, r.URL.Path)
		return jsonResponse(r, `{}`), nil
	})
	h, admin, path := nativeServicesFixture(t, "", nil, transport)
	run := func(token, cmd string, data any, status, code int) map[string]any {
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
	if w := performFormRequest(h, "/api/v1/user/manage", admin, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"strong-password"}, "pris": {""}}); w.Code != 200 {
		t.Fatal(w.Code)
	}
	viewer := loginForTest(t, h, "viewer", "strong-password")
	for cmd := range notificationPageOperations {
		run("", cmd, nil, 401, 401)
		run(viewer, cmd, nil, 403, 403)
	}
	for i := 1; i <= 3; i++ {
		events := []string{"custom_message", ""}
		if i == 2 {
			events = nil
		}
		run(admin, "update_message_client", map[string]any{"type": "webhook", "config": fmt.Sprintf(`{"url":"https://hook.fixture/%d","method":"POST"}`, i), "name": "Fixture", "interactive": "0", "enabled": i != 3, "switchs": events}, 200, 0)
	}
	if got := run(admin, "get_message_client", nil, 200, 0)["detail"].(map[string]any); len(got) != 3 {
		t.Fatal(got)
	}
	run(admin, "test_message_client", map[string]any{"type": "webhook", "config": `{"url":"https://hook.fixture/test","method":"POST"}`}, 200, 0)
	run(admin, "send_plugin_message", map[string]any{"title": "Plugin", "message_clients": []int{2}}, 200, 0)
	run(admin, "send_custom_message", map[string]any{"title": "Custom", "message_clients": 2}, 200, 0)
	run(admin, "send_custom_message", map[string]any{"title": "Missing"}, 200, 1)
	run(admin, "check_message_client", map[string]any{"cid": 1, "flag": "enable", "checked": false}, 200, 0)
	run(admin, "send_plugin_message", map[string]any{"title": "Center only"}, 200, 0)
	run(admin, "send_custom_message", map[string]any{"title": "Disabled", "message_clients": "1"}, 400, 400)
	if !reflect.DeepEqual(delivered, []string{"/test", "/1", "/2"}) {
		t.Fatal(delivered)
	}
	store, err := notificationconfig.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	msgs, err := store.SystemMessages(t.Context(), 20, 0, "")
	if err != nil || len(msgs) != 3 || msgs[0].Title != "Center only" {
		t.Fatal(msgs, err)
	}
	h, err = newHandler(config.Config{ApplicationConfigPath: filepath.Join(filepath.Dir(path), "config.yaml"), DisableLegacy: true}, transport)
	if err != nil {
		t.Fatal(err)
	}
	admin = loginForTest(t, h, "admin", "password")
	run(admin, "update_message_client", map[string]any{"cid": "2", "type": "webhook", "name": "Edited", "enabled": 1, "switchs": `["custom_message"]`, "config": `{"url":"https://hook.fixture/edited","method":"POST"}`}, 200, 0)
	if rec := run(admin, "get_message_client", map[string]any{"cid": 2}, 200, 0)["detail"].(map[string]any); rec["name"] != "Edited" {
		t.Fatal(rec)
	}
	run(admin, "update_message_client", map[string]any{"cid": "2", "type": "telegram", "name": "Replacement", "interactive": 1, "config": "{}"}, 200, 0)
	if rec := run(admin, "get_message_client", map[string]any{"cid": 2}, 200, 0)["detail"]; rec != nil {
		t.Fatal(rec)
	}
	run(admin, "delete_message_client", map[string]any{"cid": 4}, 200, 0)
	if got := run(admin, "get_message_client", nil, 200, 0)["detail"].(map[string]any); len(got) != 2 {
		t.Fatal(got)
	}
	// The first receiver has malformed historical config. The next opted-in
	// receiver and the message center must still receive the broadcast.
	if _, err := store.Save(t.Context(), notificationconfig.Channel{ID: 1, Name: "Damaged", Type: "webhook", Enabled: 1, Config: " null ", Switches: `["custom_message"]`}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus(t.Context(), 3, false, true); err != nil {
		t.Fatal(err)
	}
	run(admin, "send_plugin_message", map[string]any{"title": "Partial"}, 502, 502)
	if !reflect.DeepEqual(delivered, []string{"/test", "/1", "/2", "/3"}) {
		t.Fatal(delivered)
	}
	msgs, err = store.SystemMessages(t.Context(), 20, 0, "")
	if err != nil || len(msgs) != 4 || msgs[0].Title != "Partial" {
		t.Fatal(msgs, err)
	}

}
