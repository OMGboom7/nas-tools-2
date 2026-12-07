package httpserver

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestClassicImageBrowserSession(t *testing.T) {
	const src = "http://127.0.0.1:8000/media/Items/id/Images/Primary?tag=test&quality=90"
	const data = "GIF89a\x01\x00\x01\x00"
	hits := 0
	h, _, _ := nativeServicesFixture(t, "emby: {host: 'http://127.0.0.1:8000/media', api_key: private}\n", nil, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		hits++
		if r.URL.String() != src || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" || r.Header.Get("X-Emby-Token") != "" {
			t.Fatal("unexpected image request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data)), Header: make(http.Header), Request: r}, nil
	}))
	login := performFormRequest(h, "/api/v1/user/login", "", url.Values{"username": {"admin"}, "password": {"password"}})
	cookies := login.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != classicImageCookie || cookies[0].Path != "/img" || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("missing scoped image cookie")
	}
	get := func(method, source, tag string, cookie *http.Cookie, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/img?url="+url.QueryEscape(source), nil)
		req.Header.Set("If-None-Match", tag)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("got %d want %d: %s", w.Code, status, w.Body.String())
		}
		return w
	}
	first := get("GET", src, "", cookies[0], 200)
	tag := first.Header().Get("ETag")
	if tag == "" || first.Body.String() != data || first.Header().Get("Content-Type") != "image/gif" {
		t.Fatal("invalid image")
	}
	get("GET", src, tag, cookies[0], 304)
	get("GET", src, fmt.Sprintf("%x", sha256.Sum256([]byte(src))), cookies[0], 304)
	if get("HEAD", src, "", cookies[0], 200).Body.Len() != 0 {
		t.Fatal("HEAD included body")
	}
	get("GET", src, tag, nil, 401)
	get("GET", "", tag, cookies[0], 400)
	get("GET", "http://127.0.0.1:8000/private", "", cookies[0], 403)
	if hits != 1 {
		t.Fatal("unexpected fetch count", hits)
	}
}

func TestClassicImageSourcesAndCache(t *testing.T) {
	settings := map[string]any{"plex": map[string]any{"play_host": "plex.test/base"}, "app": map[string]any{"tmdb_image_url": "https://mirror.test"}}
	for raw, want := range map[string]bool{
		"http://plex.test/base/library/metadata/5/thumb/3":    true,
		"http://plex.test/base/library/metadata/5/thumb/../1": false,
		"http://plex.test/base/library/metadata/%35/thumb/3":  false,
		"https://mirror.test/t/p/w500/one.jpg":                true,
		"http://mirror.test/t/p/w500/one.jpg":                 false,
	} {
		u, _ := url.Parse(raw)
		if configuredClassicImage(u, settings) != want {
			t.Error(raw)
		}
	}
	p, err := newMediaImageProxy(nil)
	if err != nil {
		t.Fatal(err)
	}
	p.publicImages = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		wantsRef := r.URL.Host == "img.doubanio.com"
		if (r.Header.Get("Referer") == "https://movie.douban.com") != wantsRef {
			t.Fatal("unexpected referer")
		}
		res := &http.Response{Header: make(http.Header), Request: r, Body: io.NopCloser(strings.NewReader("<html></html>")), StatusCode: 200}
		switch r.URL.Host {
		case "img.doubanio.com":
			res.StatusCode = 302
			res.Header.Set("Location", "https://cdn.test/p")
		case "large.test":
			res.ContentLength = maxMediaImageSize + 1
		}
		return res, nil
	})
	for raw, status := range map[string]int{"https://img.doubanio.com/p": 415, "https://large.test/p": 413} {
		u, _ := url.Parse(raw)
		if _, got := p.fetchClassicImage(t.Context(), u, false); got != status {
			t.Fatalf("%d want %d", got, status)
		}
	}
	c := new(classicImageCache)
	for i := 0; i < 130; i++ {
		c.put([32]byte{byte(i)}, classicImage{body: []byte("x"), expires: time.Now().Add(time.Hour)})
	}
	if _, ok := c.get([32]byte{}); ok || c.size != 128 {
		t.Fatal("cache eviction")
	}
	c.put([32]byte{129}, classicImage{})
	if _, ok := c.get([32]byte{129}); ok || c.size != 127 {
		t.Fatal("expired cache entry")
	}
}
