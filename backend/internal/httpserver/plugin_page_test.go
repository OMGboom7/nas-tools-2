package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

func TestPluginPageRequiresLocalData(t *testing.T) {
	h, err := newHandler(config.Config{LegacyBackendURL: "http://legacy:3000"}, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected upstream %s", r.URL.Path)
		return nil, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, token string
		status    int
	}{
		{"DoubanSync", "", 401}, {"bad.id", "fixture", 400}, {"DoubanSync", "fixture", 503}, {"ExternalPage", "fixture", 503},
	} {
		for _, w := range []*httptest.ResponseRecorder{
			nativeJSONRequest(h, "GET", "/api/v1/plugins/"+tc.id+"/page", tc.token, ""),
			performFormRequest(h, "/api/v1/plugin/page", tc.token, url.Values{"id": {tc.id}}),
		} {
			if w.Code != tc.status {
				t.Fatal(tc.id, w.Code, w.Body.String())
			}
		}
	}
}

func TestPluginRecordActionsRequireLocalStorageAndNeverForward(t *testing.T) {
	h, err := newHandler(config.Config{LegacyBackendURL: "http://legacy:3000"}, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("forwarded plugin mutation to %s", r.URL.Path)
		return nil, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	for id, record := range map[string]string{
		"DoubanSync": "001", "DoubanRank": "42", "MovieRandom": "9007199254740993",
		"MediaLibraryArchive": "归档_20260919080000.md",
	} {
		body := `{"recordId":"` + record + `","confirmation":"` + record + `"}`
		if w := nativeJSONRequest(h, "DELETE", "/api/v1/plugins/"+id+"/page/records", "fixture", body); w.Code != 503 {
			t.Fatal(id, w.Code, w.Body.String())
		}
		form := url.Values{"id": {id}, "action": {"delete"}, "record_id": {record}, "confirmation": {record}}
		if w := performFormRequest(h, "/api/v1/plugin/page/action", "fixture", form); w.Code != 503 {
			t.Fatal(id, w.Code, w.Body.String())
		}
		if w := performFormRequest(h, "/api/v1/plugin/page/action", "", form); w.Code != 401 {
			t.Fatal(id, w.Code)
		}
	}
	const path = "/api/v1/plugin/page/action"
	if w := nativeJSONRequest(h, "GET", path, "fixture", ""); w.Code != 405 || w.Header().Get("Allow") != "POST" {
		t.Fatal(w.Code, w.Header())
	}
	if w := performFormRequest(h, path, "fixture", url.Values{"id": {"DoubanRank"}, "action": {"run"}}); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestExternalPageStaysLocalForAllClients(t *testing.T) {
	h, admin, db := nativeServicesFixture(t, "", nil, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected upstream %s", r.URL.Path)
		return nil, nil
	}))
	store, err := systemconfig.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Set(t.Context(), "plugin.ExternalPage", `{"value":"private-fixture"}`); err != nil {
		t.Fatal(err)
	}
	if w := performFormRequest(h, "/api/v1/user/manage", admin, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"strong-password"}, "pris": {""}}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	viewer := loginForTest(t, h, "viewer", "strong-password")
	for _, installed := range []bool{false, true} {
		if installed {
			if err := store.Set(t.Context(), "UserInstalledPlugins", `["ExternalPage"]`); err != nil {
				t.Fatal(err)
			}
		}
		for _, actor := range []struct {
			token  string
			status int
		}{{"", 401}, {viewer, 404}, {admin, 404}} {
			want := actor.status
			if installed && actor.token == admin {
				want = 409
			}
			for _, w := range pluginPageClients(h, actor.token, "ExternalPage") {
				if w.Code != want || strings.Contains(w.Body.String(), "private-fixture") {
					t.Fatal(w.Code, w.Body.String())
				}
			}
		}
	}
	if v, err := store.Get(t.Context(), "plugin.ExternalPage"); err != nil || v != `{"value":"private-fixture"}` {
		t.Fatal(v, err)
	}
}

func pluginPageClients(h http.Handler, token, id string) []*httptest.ResponseRecorder {
	return []*httptest.ResponseRecorder{
		nativeJSONRequest(h, "GET", "/api/v1/plugins/"+id+"/page", token, ""),
		performFormRequest(h, "/api/v1/plugin/page", token, url.Values{"id": {id}}),
		nativeJSONRequest(h, "POST", "/do", token, `{"cmd":"get_plugin_page","data":{"id":"`+id+`"}}`),
	}
}

func TestBundledPluginPagesAcrossDeployments(t *testing.T) {
	f := newIyuuFixture(t)
	catalog, err := bundledPluginCatalog()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for id, e := range catalog {
		if e.HasPage {
			ids = append(ids, id)
		}
	}
	if len(ids) != 10 {
		t.Fatalf("review the page inventory: %v", ids)
	}
	list, err := json.Marshal(ids)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("UPDATE SYSTEM_DICT SET VALUE=? WHERE TYPE='SystemConfig' AND KEY='UserInstalledPlugins'", string(list)); err != nil {
		t.Fatal(err)
	}
	mixed, err := newHandler(config.Config{ApplicationConfigPath: f.config, LegacyBackendURL: "http://legacy:3000"}, roundTripFunc(f.upstream))
	if err != nil {
		t.Fatal(err)
	}
	for name, h := range map[string]http.Handler{"mixed": mixed, "go": f.handler} {
		listing := nativeJSONRequest(h, "GET", "/api/v1/plugins", f.token, "")
		var reply struct{ Data pluginsData }
		if listing.Code != 200 || json.Unmarshal(listing.Body.Bytes(), &reply) != nil {
			t.Fatal(listing.Code, listing.Body.String())
		}
		visible := map[string]bool{}
		for _, item := range reply.Data.Items {
			visible[item.ID] = item.Installed && item.CanViewPage
		}
		for _, id := range ids {
			if !visible[id] {
				t.Fatalf("%s hides installed %s page", name, id)
			}
			t.Run(name+"/"+id, func(t *testing.T) {
				var title string
				for i, w := range pluginPageClients(h, f.token, id) {
					var page struct {
						Code    int
						Data    struct{ Title string }
						Content string
					}
					if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Code != 0 || page.Data.Title == "" || w.Header().Get("Cache-Control") != "private, no-store" {
						t.Fatal(i, w.Code, w.Body.String())
					}
					if i == 0 {
						title = page.Data.Title
					}
					if page.Data.Title != title || i == 2 && !strings.Contains(page.Content, `href="/plugins/`+id+`"`) {
						t.Fatal(i, page)
					}
				}
			})
		}
		w := performFormRequest(h, "/api/v1/plugin/page", f.token, url.Values{"id": {"DoubanSync"}, "after": {"invalid"}})
		if w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestHelperHelpAcrossModesAndLegacyClients(t *testing.T) {
	mixed, admin, db := nativeServicesFixture(t, "", nil, nil)
	native, err := newHandler(config.Config{ApplicationConfigPath: filepath.Join(filepath.Dir(db), "config.yaml"), DisableLegacy: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	store, err := systemconfig.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const route = "/api/v1/plugins/DownloaderHelper/page"
	if w := nativeJSONRequest(mixed, "GET", route, admin, ""); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := store.Set(t.Context(), "UserInstalledPlugins", `["DownloaderHelper","Customization"]`); err != nil {
		t.Fatal(err)
	}
	if err := store.Set(t.Context(), helperControlKey, `{"Last":"private-job-result"}`); err != nil {
		t.Fatal(err)
	}
	if w := performFormRequest(mixed, "/api/v1/user/manage", admin, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"strong-password"}, "pris": {""}}); w.Code != 200 {
		t.Fatal(w.Code)
	}
	viewer := loginForTest(t, mixed, "viewer", "strong-password")
	for _, deployment := range []struct {
		h             http.Handler
		showAdminRuns bool
	}{{mixed, false}, {native, true}} {
		for _, actor := range []struct {
			token string
			admin bool
		}{{admin, true}, {viewer, false}} {
			h := deployment.h
			list := nativeJSONRequest(h, "GET", "/api/v1/plugins", actor.token, "")
			var catalog struct{ Data pluginsData }
			if list.Code != 200 || json.Unmarshal(list.Body.Bytes(), &catalog) != nil {
				t.Fatal("catalog read failed", list.Code)
			}
			found := false
			for _, item := range catalog.Data.Items {
				if item.ID == helperID {
					found = item.CanViewPage && item.HasPage && (!deployment.showAdminRuns || item.ActionsAvailable == actor.admin)
				}
			}
			if !found {
				t.Fatal("help link and management permissions disagree")
			}
			for _, w := range []*httptest.ResponseRecorder{
				nativeJSONRequest(h, "GET", route, actor.token, ""),
				performFormRequest(h, "/api/v1/plugin/page", actor.token, url.Values{"id": {helperID}}),
				nativeJSONRequest(h, "POST", "/do", actor.token, `{"cmd":"get_plugin_page","data":{"id":"DownloaderHelper"}}`),
			} {
				body := w.Body.String()
				if w.Code != 200 || !strings.Contains(body, "全局配置") || !strings.Contains(body, "自动删种") || strings.Contains(body, "private-job-result") != (actor.admin && deployment.showAdminRuns) {
					t.Fatal(w.Code, body)
				}
			}
		}
	}
	for _, w := range []*httptest.ResponseRecorder{
		nativeJSONRequest(mixed, "GET", "/api/v1/plugins/Customization/page", admin, ""),
		performFormRequest(mixed, "/api/v1/plugin/page", admin, url.Values{"id": {"Customization"}}),
	} {
		if w.Code != 404 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestPluginPageRecordDeleteRejectsUnsupportedOrInvalidRecord(t *testing.T) {
	t.Parallel()
	requests := 0
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		requests++
		return jsonResponse(request, `{"code":0}`), nil
	})
	handler, _ := newHandler(config.Config{LegacyBackendURL: "http://legacy:3000"}, transport)

	unsupported := httptest.NewRequest(http.MethodDelete, "/api/v1/plugins/AutoSignin/page/records", strings.NewReader(`{"recordId":"12345"}`))
	unsupported.Header.Set("Authorization", "test-token")
	unsupportedResponse := httptest.NewRecorder()
	handler.ServeHTTP(unsupportedResponse, unsupported)
	if unsupportedResponse.Code != http.StatusNotFound {
		t.Fatalf("unsupported status = %d: %s", unsupportedResponse.Code, unsupportedResponse.Body.String())
	}

	invalid := httptest.NewRequest(http.MethodDelete, "/api/v1/plugins/MovieRandom/page/records", strings.NewReader(`{"recordId":"../../etc"}`))
	invalid.Header.Set("Authorization", "test-token")
	invalidResponse := httptest.NewRecorder()
	handler.ServeHTTP(invalidResponse, invalid)
	if invalidResponse.Code != http.StatusBadRequest || requests != 0 {
		t.Fatalf("invalid status = %d, requests = %d: %s", invalidResponse.Code, requests, invalidResponse.Body.String())
	}
}
