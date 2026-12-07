package httpserver

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func noPluginUpstream(t *testing.T) http.RoundTripper {
	t.Helper()
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected outgoing plugin request %s %s", r.Method, r.URL.Path)
		return nil, nil
	})
}

func TestPluginRoutesRequireLocalStateWithoutContactingOldBackend(t *testing.T) {
	h, err := newHandler(config.Config{LegacyBackendURL: "http://legacy:3000"}, noPluginUpstream(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/v1/plugins"}, {"GET", "/api/v1/plugins/CustomReleaseGroups"}, {"PUT", "/api/v1/plugins/CustomReleaseGroups"}, {"POST", "/api/v1/plugins/CustomReleaseGroups/install"}, {"DELETE", "/api/v1/plugins/CustomReleaseGroups"},
	} {
		w := nativeJSONRequest(h, route.method, route.path, "sample-token", "")
		if w.Code != 503 {
			t.Fatal(route, w.Code, w.Body.String())
		}
	}
	for _, action := range []string{"apps", "list", "install", "uninstall", "config", "status"} {
		w := performFormRequest(h, "/api/v1/plugin/"+action, "sample-token", url.Values{"id": {"CustomReleaseGroups"}})
		if w.Code != 503 {
			t.Fatal(action, w.Code, w.Body.String())
		}
	}
}
