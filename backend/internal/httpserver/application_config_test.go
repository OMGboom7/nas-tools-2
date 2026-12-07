package httpserver

import (
	"bytes"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/auth"
	"github.com/0xforee/nas-tools/backend/internal/config"
)

func TestApplicationConfigRoundTrip(t *testing.T) {
	const source = "# preserved\nbase: &defaults {login_user: admin, login_password: password, proxies: {https: private-proxy}}\napp: *defaults\nsecurity: {api_key: signing-secret}\nopenai: {api_key: private-openai}\n"
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	h, err := New(config.Config{ApplicationConfigPath: path, DisableLegacy: true})
	if err != nil {
		t.Fatal(err)
	}
	token := loginForTest(t, h, "admin", "password")
	read := func(file string) string {
		t.Helper()
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	basic := func(token string) string {
		t.Helper()
		r := nativeJSONRequest(h, "GET", "/api/v1/config/basic", token, "")
		if r.Code != 200 || r.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(r.Code)
		}
		return r.Body.String()
	}
	if body := basic(token); !strings.Contains(body, `"configured":true`) || strings.Contains(body, "private-openai") || strings.Contains(body, "private-proxy") || strings.Contains(body, "signing-secret") || strings.Contains(body, `"value":"password"`) {
		t.Fatal("basic settings projection")
	}
	do := func(items string, status int) {
		t.Helper()
		r := nativeJSONRequest(h, "POST", "/do", token, `{"cmd":"update_config","data":`+items+`}`)
		if r.Code != status {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	// Pure Go startup can migrate existing settings and create its own backup.
	before := read(path)
	backupBefore, backupErr := os.ReadFile(path + ".bak")
	for _, preview := range []string{"true", "false"} {
		do(`{"app":{"login_user":"name"},"test":`+preview+`}`, 400)
		do(`{"app":{},"app.domain":"other","test":`+preview+`}`, 400)
		do(`{"media.category":"config","test":`+preview+`}`, 400)
	}
	do(`{"test":true,"security.api_key":"rotated","app.login_user":"next"}`, 200)
	if read(path) != before {
		t.Fatal("preview or invalid input changed source")
	}
	if after, err := os.ReadFile(path + ".bak"); os.IsNotExist(err) != os.IsNotExist(backupErr) || !bytes.Equal(after, backupBefore) {
		t.Fatal("preview or invalid input changed backup")
	}
	do(`{"app.domain":"example.invalid","test":false,"app.proxies":"proxy:8080","extension.ids":[9007199254740993,true]}`, 200)
	saved := read(path)
	if read(path+".bak") != before || !strings.Contains(saved, "9007199254740993") || !strings.Contains(saved, "# preserved") || strings.Contains(saved, "test:") {
		t.Fatal("incorrect persistence")
	}
	store := config.NewStore(path)
	state, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if objectValue(state["base"])["domain"] != nil || objectValue(objectValue(state["app"])["proxies"])["https"] != "http://proxy:8080" {
		t.Fatal("unexpected alias or proxy update")
	}
	r := performFormRequest(h, "/api/v1/config/update", token, url.Values{"items": {`{"media.category":"Films"}`}})
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	r = nativeJSONRequest(h, "POST", "/api/v1/config/update", token, `{"items":{"app.domain":"invalid"}}{}`)
	if r.Code != 400 {
		t.Fatal("accepted trailing JSON")
	}
	var out bytes.Buffer
	err = ApplicationConfigCommand(path, "update", strings.NewReader(`{"app":{"login_user":"next","login_password":"next-password"},"security.api_key":"rotated"}`), &out)
	if err != nil || !strings.Contains(out.String(), `"code":0`) {
		t.Fatal(err, out.String())
	}
	if r := nativeJSONRequest(h, "GET", "/api/v1/config/basic", token, ""); r.Code != 401 {
		t.Fatalf("old signing key still valid: %d", r.Code)
	}
	basic(loginForTest(t, h, "next", "next-password"))
	if strings.Contains(read(path), "next-password") {
		t.Fatal("section replacement stored plaintext")
	}
}

func TestApplicationConfigDraftAndPermissions(t *testing.T) {
	calls := 0
	h, admin, dbPath := nativeServicesFixture(t, "emby: {host: saved.invalid, api_key: saved-key}\n", nil, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Hostname() != "draft.invalid" || r.Header.Get("X-Emby-Token") != "draft-key" {
			t.Fatal("draft mixed with saved host or token")
		}
		return jsonResponse(r, `{"MovieCount":2}`), nil
	}))
	if r := performFormRequest(h, "/api/v1/user/manage", admin, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"viewer-password"}}); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	viewer := loginForTest(t, h, "viewer", "viewer-password")
	const draft = `{"cmd":"test_connection","data":{"command":"app.mediaserver.client.emby|Emby","items":{"emby.host":"draft.invalid","emby.api_key":"draft-key"}}}`
	for _, tc := range []struct{ method, path, body string }{{"GET", "/api/v1/config/basic", ""}, {"POST", "/do", draft}, {"POST", "/do", `{"cmd":"update_config","data":{"app.domain":"x"}}`}} {
		if r := nativeJSONRequest(h, tc.method, tc.path, viewer, tc.body); r.Code != 403 {
			t.Fatal(tc.path, r.Code)
		}
	}
	if r := nativeJSONRequest(h, "POST", "/do", admin, strings.Replace(draft, "draft-key", "", 1)); !strings.Contains(r.Body.String(), `"code":1`) || calls != 0 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := nativeJSONRequest(h, "POST", "/do", admin, draft); !strings.Contains(r.Body.String(), `"code":0`) || calls != 1 {
		t.Fatal(r.Code, r.Body.String())
	}
	path := filepath.Join(filepath.Dir(dbPath), "config.yaml")
	manager, err := auth.NewTokenManager("native-services-secret")
	if err != nil {
		t.Fatal(err)
	}
	oldViewer, err := manager.Issue("viewer", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := ApplicationConfigCommand(path, "update", strings.NewReader(`{"app.login_user":"viewer"}`), &out); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{admin, viewer, oldViewer} {
		if r := nativeJSONRequest(h, "GET", "/api/v1/config/basic", token, ""); r.Code != 401 {
			t.Fatal("role change did not invalidate session", r.Code)
		}
	}
	loginForTest(t, h, "viewer", "password")
}
