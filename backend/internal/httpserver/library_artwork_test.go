package httpserver

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClassicArtworkRequiresIssuingSession(t *testing.T) {
	fetches := 0
	h, token, _ := nativeServicesFixture(t, "media: {media_server: emby}\nemby: {host: https://emby.test, api_key: fixture-secret}\n", nil, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "emby.test" || r.Header.Get("X-Emby-Token") != "fixture-secret" {
			t.Fatal("unexpected media request", r.URL.Path)
		}
		switch r.URL.Path {
		case "/Users":
			return jsonResponse(r, `[{"Id":"v","Name":"admin"}]`), nil
		case "/emby/System/Info":
			return jsonResponse(r, `{"Id":"server"}`), nil
		case "/Users/v/Items/Resume":
			return jsonResponse(r, `{"Items":[{"Id":"film","Type":"Movie","Name":"Fixture"}]}`), nil
		case "/Items/film/Images/Primary":
			fetches++
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"image/png"}}, Body: io.NopCloser(strings.NewReader("fixture-image")), Request: r}, nil
		default:
			t.Fatal(r.URL.Path)
			return nil, nil
		}
	}))
	req := httptest.NewRequest("POST", "/do", strings.NewReader(`{"cmd":"get_library_resume","data":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", token)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	list := httptest.NewRecorder()
	h.ServeHTTP(list, req)
	var result struct{ List []struct{ Image string } }
	if list.Code != 200 || json.Unmarshal(list.Body.Bytes(), &result) != nil || len(result.List) != 1 {
		t.Fatal(list.Body.String())
	}
	img := result.List[0].Image
	cookies := list.Result().Cookies()
	if !strings.HasPrefix(img, classicArtworkPath+"?") || len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].Path != classicArtworkPath || cookies[0].SameSite != http.SameSiteStrictMode || strings.Contains(img, token) || cookies[0].Value == token {
		t.Fatal("invalid classic image or cookie")
	}
	get := func(path, auth, etag string, cookie *http.Cookie, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", auth)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("status %d expected %d: %s", w.Code, status, w.Body.String())
		}
		return w
	}
	first := get(img, "", "", cookies[0], 200)
	if first.Body.String() != "fixture-image" || !strings.HasPrefix(first.Header().Get("Cache-Control"), "private") || first.Header().Get("ETag") == "" {
		t.Fatal("unexpected image headers or bytes")
	}
	get(img, token, "", nil, 200)
	etag := first.Header().Get("ETag")
	get(img, "", etag, cookies[0], 304)
	get(img, "", etag, nil, 401)
	get(img, "", etag, &http.Cookie{Name: classicArtworkCookie, Value: "truncated"}, 401)
	other := loginForTest(t, h, "admin", "password")
	get(img, other, etag, cookies[0], 403)
	get(strings.Replace(img, classicArtworkPath, "/api/v1/dashboard/image", 1), "", "", nil, 403)
	logout := nativeJSONRequest(h, "POST", "/api/v1/system/logout", token, "")
	if logout.Code != 200 {
		t.Fatal("logout", logout.Code)
	}
	get(img, "", etag, cookies[0], 401)
	if fetches != 2 {
		t.Fatal("unexpected media requests", fetches)
	}
}
