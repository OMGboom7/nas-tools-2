package httpserver

import (
	"net/http"
	"strings"
	"testing"
)

func TestMediaActivityOriginalEnvelopesAndLogin(t *testing.T) {
	fail := false
	calls := 0
	h, token, _ := nativeServicesFixture(t, "media: {media_server: jellyfin}\njellyfin: {host: http://fixture.media/prefix, api_key: fixture-password}\n", nil, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/prefix/System/ActivityLog/Entries" || r.Header.Get("X-Emby-Token") != "fixture-password" {
			t.Fatal(r.URL.Path)
		}
		if fail {
			return jsonResponse(r, "{}"), nil
		}
		return jsonResponse(r, `{"Items":[{"Type":"VideoPlayback","Name":"Fixture movie","Date":"2026-12-02T09:00:00Z","PrivateField":"secret-data"}]}`), nil
	}))
	for _, endpoint := range []string{"/api/v1/library/mediaserver/playhistory", "/do", "/api/v1/dashboard/activity"} {
		fail = false
		method := "POST"
		body := ""
		if endpoint == "/do" {
			body = `{"cmd":"get_library_playhistory","data":{}}`
		} else if endpoint == "/api/v1/dashboard/activity" {
			method = "GET"
		}
		before := calls
		r := nativeJSONRequest(h, method, endpoint, "bad", body)
		if r.Code != 401 || calls != before {
			t.Fatal(endpoint, r.Code, calls)
		}
		for _, invalid := range []bool{false, true} {
			fail = invalid
			status := 200
			if fail && method == "GET" {
				status = 502
			}
			r = nativeJSONRequest(h, method, endpoint, token, body)
			out := decodeCacheReply(t, r, status)
			if strings.Contains(r.Body.String(), "secret-data") || strings.Contains(r.Body.String(), "fixture-password") {
				t.Fatal("unexpected private field")
			}
			if status == 502 {
				continue
			}
			if endpoint != "/do" {
				out = out["data"].(map[string]any)
			}
			items := out["result"].([]any)
			if fail && len(items) != 0 || !fail && (len(items) != 1 || items[0].(map[string]any)["event"] != "Fixture movie") {
				t.Fatal(endpoint, items)
			}
		}
	}
}
