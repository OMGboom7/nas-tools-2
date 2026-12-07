package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestNetworkTestUsesNativeTransport(t *testing.T) {
	var requested string
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Host == "legacy" {
			t.Fatalf("network test contacted Flask: %s", request.URL)
		}
		requested = request.URL.String()
		return jsonResponse(request, `{}`), nil
	})
	handler, token, _ := nativeServicesFixture(t, "", nil, transport)
	for _, test := range []struct{ target, want string }{
		{"example.com/check", "https://example.com/check"},
		{"image.tmdb.org", "https://image.tmdb.org/t/p/w500/wwemzKWzjKYJFfCeiB57q3r4Bcm.png"},
		{"qyapi.weixin.qq.com", "https://qyapi.weixin.qq.com/cgi-bin/message/send"},
	} {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/service/network/test", strings.NewReader(url.Values{"url": {test.target}}.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Authorization", token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK || requested != test.want {
			t.Fatalf("target %q: status=%d requested=%q body=%s", test.target, response.Code, requested, response.Body.String())
		}
		var result struct {
			Res  bool   `json:"res"`
			Time string `json:"time"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || !result.Res || !strings.HasSuffix(result.Time, " 毫秒") {
			t.Fatalf("target %q: response=%s err=%v", test.target, response.Body.String(), err)
		}
	}
}

func TestNetworkTestRejectsUnauthorizedAndInvalidTarget(t *testing.T) {
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		t.Fatalf("invalid network test made outbound request: %s", request.URL)
		return nil, nil
	})
	handler, token, _ := nativeServicesFixture(t, "", nil, transport)
	for _, test := range []struct {
		target, auth string
		status       int
	}{
		{"example.com", "", http.StatusUnauthorized},
		{"example.com", "invalid", http.StatusUnauthorized},
		{"https://example.com", token, http.StatusBadRequest},
		{"user:pass@example.com", token, http.StatusBadRequest},
		{"example.com#fragment", token, http.StatusBadRequest},
	} {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/service/network/test", strings.NewReader(url.Values{"url": {test.target}}.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Authorization", test.auth)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != test.status {
			t.Fatalf("target %q: got %d, want %d: %s", test.target, response.Code, test.status, response.Body.String())
		}
	}
}

func TestSystemVersionUsesGitHubWithoutLegacy(t *testing.T) {
	var paths []string
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Host != "api.github.com" || request.Header.Get("User-Agent") == "" || request.Header.Get("Accept") != "application/vnd.github+json" {
			t.Fatalf("unexpected version request: %s", request.URL)
		}
		paths = append(paths, request.URL.Path)
		switch request.URL.Path {
		case "/repos/0xforee/nas-tools/releases/latest":
			return jsonResponse(request, `{"tag_name":"v1.2.3","html_url":"https://github.com/0xforee/nas-tools/releases/tag/v1.2.3"}`), nil
		case "/repos/0xforee/nas-tools/commits/master":
			return jsonResponse(request, `{"sha":"abcdef123456"}`), nil
		default:
			t.Fatalf("unexpected path: %s", request.URL.Path)
			return nil, nil
		}
	})
	handler, token, _ := nativeServicesFixture(t, "", nil, transport)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/system/version", nil)
	request.Header.Set("Authorization", token)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || len(paths) != 2 || !strings.Contains(response.Body.String(), `"version":"v1.2.3"`) || !strings.Contains(response.Body.String(), `"code":0`) {
		t.Fatalf("version response=%d %s; paths=%v", response.Code, response.Body.String(), paths)
	}
}

func TestSystemVersionFailureStaysNative(t *testing.T) {
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Host != "api.github.com" {
			t.Fatalf("version contacted Flask: %s", request.URL)
		}
		result := jsonResponse(request, `{}`)
		result.StatusCode = http.StatusServiceUnavailable
		return result, nil
	})
	handler, token, _ := nativeServicesFixture(t, "", nil, transport)
	for _, auth := range []string{"", "invalid", token} {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/system/version", nil)
		request.Header.Set("Authorization", auth)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if auth != token && response.Code != http.StatusUnauthorized {
			t.Fatalf("unauthorized version response=%d %s", response.Code, response.Body.String())
		}
		if auth == token && (response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"code":-1`)) {
			t.Fatalf("failed version response=%d %s", response.Code, response.Body.String())
		}
	}
}

func TestClassicSystemDiagnostics(t *testing.T) {
	var requests []string
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests = append(requests, r.URL.String())
		switch r.URL.Host {
		case "image.tmdb.org":
			return jsonResponse(r, "{}"), nil
		case "api.github.com":
			if strings.HasSuffix(r.URL.Path, "/latest") {
				return jsonResponse(r, `{"tag_name":"fixture","html_url":"https://github.com/example/release"}`), nil
			}
			return jsonResponse(r, `{"sha":"fixture"}`), nil
		default:
			t.Fatalf("unexpected destination %s", r.URL.Host)
			return nil, nil
		}
	})
	handler, admin, _ := nativeServicesFixture(t, "", nil, transport)
	post := func(token, cmd string, data any, status int) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"cmd": cmd, "data": data})
		reply := nativeJSONRequest(handler, "POST", "/do", token, string(body))
		if reply.Code != status {
			t.Fatalf("%s HTTP %d: %s", cmd, reply.Code, reply.Body)
		}
		var result map[string]any
		if err := json.Unmarshal(reply.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	for _, cmd := range []string{"version", "net_test", "get_system_processes"} {
		post("", cmd, nil, 401)
	}
	post(admin, "user_manager", map[string]any{"oper": "add", "name": "viewer", "password": "fixture-password", "pris": []string{"探索"}}, 200)
	viewer := loginForTest(t, handler, "viewer", "fixture-password")
	post(viewer, "net_test", "image.tmdb.org", 403)
	post(viewer, "get_system_processes", nil, 403)
	post(admin, "net_test", map[string]any{"url": "image.tmdb.org"}, 400)
	if len(requests) != 0 {
		t.Fatal("invalid or unauthorized request reached transport")
	}
	if r := post(admin, "net_test", "image.tmdb.org", 200); r["res"] != true || requests[0] != "https://image.tmdb.org/t/p/w500/wwemzKWzjKYJFfCeiB57q3r4Bcm.png" {
		t.Fatal("unexpected network result", r)
	}
	if r := post(viewer, "version", nil, 200); r["code"] != float64(0) || r["version"] != "fixture" {
		t.Fatal("unexpected version", r)
	}
	reply := nativeJSONRequest(handler, "GET", "/api/v1/service/network/targets", admin, "")
	var targets struct {
		Targets []string `json:"targets"`
	}
	if reply.Code != 200 || json.Unmarshal(reply.Body.Bytes(), &targets) != nil || len(targets.Targets) != 6 {
		t.Fatal("invalid target list")
	}
}
