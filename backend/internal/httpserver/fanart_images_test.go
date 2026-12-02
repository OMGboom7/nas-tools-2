package httpserver

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFanartImagesCommandEmitsOnlyArtworkAndAcceptsNoCallerURL(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfg, []byte("app: {tmdb_api_key: private-token}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "webservice.fanart.tv" || r.URL.Path != "/v3/tv/30" || strings.Contains(r.URL.String(), "private-token") {
			t.Fatal("unexpected source")
		}
		return jsonResponse(r, `{"thetvdb_id":"30","tvposter":[{"url":"https://assets.fanart.tv/fanart/show.jpg"}],"seasonthumb":[{"season":"2","url":"https://assets.fanart.tv/fanart/s2.jpg"}],"private":"do not forward"}`), nil
	})
	var b bytes.Buffer
	if err := fanartImagesCommand(t.Context(), cfg, strings.NewReader(`{"kind":"tv","id":"30"}`), &b, transport); err != nil || strings.TrimSpace(b.String()) != `{"images":{"poster":"https://assets.fanart.tv/fanart/show.jpg"},"seasons":{"2":{"thumb":"https://assets.fanart.tv/fanart/s2.jpg"}}}` {
		t.Fatal(b.String(), err)
	}
	for _, v := range []string{`{"kind":"tv","id":"DB:30"}`, `{"kind":"movie","url":"http://evil.invalid"}`, `{"kind":"other","id":"30"}`, `{}{}`, strings.Repeat(" ", 5000)} {
		b.Reset()
		if err := fanartImagesCommand(t.Context(), cfg, strings.NewReader(v), &b, transport); err == nil || b.Len() != 0 {
			t.Fatal("unexpected result", b.String())
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}
