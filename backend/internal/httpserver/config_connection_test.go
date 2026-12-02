package httpserver

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

func TestClassicConfigTestUsesOnlySelectedConnections(t *testing.T) {
	const emby = "app.mediaserver.client.emby|Emby"
	const jelly = "app.mediaserver.client.jellyfin|Jellyfin"
	const plex = "app.mediaserver.client.plex|Plex"
	const pan = "app.downloader.client.pan115|Pan115"
	const pik = "app.downloader.client.pikpak|PikPak"
	calls := []string{}
	empty := false
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.Path)
		if r.URL.Query().Get("api_key") != "" {
			t.Fatal("credential in URL")
		}
		switch r.URL.Path {
		case "/jsonrpc":
			return jsonResponse(r, `{"jsonrpc":"2.0","id":"nastool-check","result":{"version":"1.36"}}`), nil
		case "/prefix/emby/Items/Counts", "/Items/Counts":
			if r.Header.Get("X-Emby-Token") != "test-key" {
				t.Fatal("wrong media credentials")
			}
			if empty {
				return jsonResponse(r, `{}`), nil
			}
			return jsonResponse(r, `{"MovieCount":0,"CustomCount":3}`), nil
		case "/":
			return jsonResponse(r, `{"MediaContainer":{"machineIdentifier":"local"}}`), nil
		case "/v1/shield/captcha/init":
			return jsonResponse(r, `{"captcha_token":"fixture"}`), nil
		case "/v1/auth/signin":
			return jsonResponse(r, `{"access_token":"fixture","sub":"u1","token_type":"Bearer"}`), nil
		}
		if r.URL.Hostname() == "webapi.115.com" {
			if !strings.Contains(r.Header.Get("Cookie"), "fixture") {
				t.Fatal("unexpected download account")
			}
			return jsonResponse(r, `{"state":true,"data":{"user_id":1}}`), nil
		}
		t.Fatalf("unexpected connection %s", r.URL.Redacted())
		return nil, nil
	})
	yaml := "aria2: {host: aria.test, port: 6800}\nemby: {host: emby.test/prefix, api_key: test-key}\njellyfin: {host: jelly.test, api_key: test-key}\nplex: {host: plex.test, token: fixture-token}\npikpak: {username: fixture@example.test, password: fixture-password}\n"
	record := downloaderconfig.Downloader{Name: "fixture", Type: "pan115", Config: `{"cookie":"UID=fixture"}`}
	mixed, _, dbPath := nativeServicesFixture(t, yaml, &record, transport)
	path := filepath.Join(filepath.Dir(dbPath), "config.yaml")
	pure, err := newHandler(config.Config{ApplicationConfigPath: path, DisableLegacy: true}, transport)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []http.Handler{mixed, pure} {
		token := loginForTest(t, h, "admin", "password")
		for _, tc := range []struct {
			cmd string
			ok  bool
			n   int
		}{{emby, true, 1}, {jelly, true, 1}, {plex, true, 1}, {pan, true, 1}, {pik, true, 2}, {"app.downloader.client.aria2|Aria2", true, 1}, {"app.indexer.client.builtin|BuiltinIndexer", true, 0}, {"", true, 0}, {"unknown selector", false, 0}, {"app.unknown|Other", false, 0}} {
			before := len(calls)
			r := performFormRequest(h, "/api/v1/config/test", token, url.Values{"command": {tc.cmd}})
			var v struct {
				Code    int
				Success bool
				Data    map[string]any
			}
			if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &v) != nil || v.Success != tc.ok || (v.Code == 0) != tc.ok || v.Data == nil || len(calls)-before != tc.n {
				t.Fatal(tc, r.Code, r.Body.String(), calls[before:])
			}
		}
		for _, tc := range []struct {
			commands []any
			ok       bool
			n        int
		}{{[]any{emby, jelly}, true, 2}, {[]any{emby, "unregistered"}, false, 0}, {[]any{emby, 123}, false, 0}, {nil, true, 0}} {
			before := len(calls)
			raw, _ := json.Marshal(map[string]any{"cmd": "test_connection", "data": map[string]any{"command": tc.commands}})
			w := nativeJSONRequest(h, "POST", "/do", token, string(raw))
			if w.Code != 200 || strings.Contains(w.Body.String(), `"code":0`) != tc.ok || len(calls)-before != tc.n {
				t.Fatal(w.Code, w.Body.String(), calls[before:])
			}
		}
		empty = true
		before := len(calls)
		raw, _ := json.Marshal(map[string]any{"cmd": "test_connection", "data": map[string]any{"command": []string{emby, plex}}})
		if w := nativeJSONRequest(h, "POST", "/do", token, string(raw)); !strings.Contains(w.Body.String(), `"code":1`) || len(calls) != before+1 {
			t.Fatal(w.Body.String(), calls[before:])
		}
		empty = false
		before = len(calls)
		if r := performFormRequest(h, "/api/v1/config/test", "", url.Values{"command": {emby}}); r.Code != 401 {
			t.Fatal(r.Code)
		}
		if r := performFormRequest(h, "/api/v1/config/test", token, url.Values{}); r.Code != 400 {
			t.Fatal(r.Code)
		}
		if len(calls) != before {
			t.Fatal("unexpected contact")
		}
	}
	store, err := downloaderconfig.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_, err = store.Upsert(t.Context(), downloaderconfig.Downloader{Name: "second", Type: "pan115", Config: `{"cookie":"UID=wrong"}`})
	if err != nil {
		t.Fatal(err)
	}
	p := configurationProbe{config.NewStore(path), dbPath, transport}
	if !p.run(t.Context(), pan) {
		t.Fatal("default account not selected")
	}
	system, err := systemconfig.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer system.Close()
	if err := system.Set(t.Context(), "DefaultDownloader", "999"); err != nil {
		t.Fatal(err)
	}
	before := len(calls)
	if p.run(t.Context(), pan) || len(calls) != before {
		t.Fatal("ambiguous account contacted")
	}
}

func TestConfigConnectionPlexAccountAndReload(t *testing.T) {
	var hosts []string
	tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		hosts = append(hosts, r.URL.Hostname())
		switch r.URL.Hostname() {
		case "plex.tv":
			if r.URL.Path == "/users/sign_in.json" {
				if r.ParseForm() != nil || r.Form.Get("user[password]") != "fixture-password" || r.URL.Scheme != "https" {
					t.Fatal("wrong Plex login")
				}
				return jsonResponse(r, `{"user":{"authentication_token":"fixture-account"}}`), nil
			}
			return jsonResponse(r, `<MediaContainer size="1"><Device name="Home" provides="server" clientIdentifier="selected" accessToken="fixture-resource"><Connection uri="https://resource.test" protocol="https"/></Device></MediaContainer>`), nil
		case "resource.test":
			if r.Header.Get("X-Plex-Token") != "fixture-resource" {
				t.Fatal("wrong resource token")
			}
			return jsonResponse(r, `{"MediaContainer":{"machineIdentifier":"selected"}}`), nil
		case "direct.test":
			if r.Header.Get("X-Plex-Token") != "direct" {
				t.Fatal("wrong direct token")
			}
			return jsonResponse(r, `{"MediaContainer":{"machineIdentifier":"selected"}}`), nil
		default:
			t.Fatal("unexpected host")
			return nil, nil
		}
	})
	h, token, dbPath := nativeServicesFixture(t, "plex: {username: fixture, password: fixture-password, servername: Home}\n", nil, tr)
	path := filepath.Join(filepath.Dir(dbPath), "config.yaml")
	for _, endpoint := range []string{"/api/v1/services/media/plex/test", "/api/v1/config/test"} {
		r := performFormRequest(h, endpoint, token, url.Values{"command": {"app.mediaserver.client.plex|Plex"}})
		if r.Code != 200 || !(strings.Contains(r.Body.String(), `"ok":true`) || strings.Contains(r.Body.String(), `"success":true`)) || strings.Contains(r.Body.String(), "fixture") {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	if strings.Join(hosts, ",") != "plex.tv,plex.tv,resource.test,plex.tv,plex.tv,resource.test" {
		t.Fatal(hosts)
	}
	if err := config.NewStore(path).Update(map[string]any{"plex.host": "direct.test", "plex.token": "direct"}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	r := performFormRequest(h, "/api/v1/config/test", token, url.Values{"command": {"app.mediaserver.client.plex|Plex"}})
	after, _ := os.ReadFile(path)
	if !strings.Contains(r.Body.String(), `"success":true`) || hosts[len(hosts)-1] != "direct.test" || string(before) != string(after) {
		t.Fatal(r.Body.String(), hosts)
	}
}

func TestConfigConnectionAccountOnlySettings(t *testing.T) {
	acct := mediaConfigRequest{Username: "fixture", Password: "fixture-password", ServerName: "Home"}
	cfg, msg := buildMediaConfig("plex", acct, nil)
	if msg != "" || cfg["plex.host"] != "" {
		t.Fatal(msg)
	}
	if _, msg := buildMediaConfig("plex", mediaConfigRequest{Token: "fixture-token"}, nil); msg == "" {
		t.Fatal("accepted token without address")
	}
	items := normalizeMediaServers(map[string]any{"plex": map[string]any{"username": acct.Username, "password": acct.Password, "servername": acct.ServerName}}, nil)
	for _, item := range items {
		if item.ID == "plex" && item.Configured && item.CanTest && item.Host == "" {
			return
		}
	}
	t.Fatal("account-only server unavailable in service list")
}
