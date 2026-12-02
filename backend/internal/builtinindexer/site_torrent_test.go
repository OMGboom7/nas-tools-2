package builtinindexer

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestClassicSiteTorrentConfirmationRedirectAndCache(t *testing.T) {
	const torrent = "d4:infod6:lengthi8e4:name8:Film.mkvee"
	const magnet = "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	var posts, public atomic.Int32
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		public.Add(1)
		if r.Method != "GET" || r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" || r.Header.Get("Authorization") != "" {
			t.Error("forwarded private site data")
		}
		w.Header().Set("Content-Disposition", `attachment; filename*=utf-8''%E7%94%B5%E5%BD%B1.torrent`)
		fmt.Fprint(w, torrent)
	}))
	defer cdn.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "session=fixture" || r.UserAgent() != "test" || r.Header.Get("Authorization") != "fixture" {
			t.Error("missing initial site credentials")
		}
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/form", 302)
		case "/form":
			fmt.Fprint(w, `<form action="/confirm"><input value="one&amp;two" name="id"></form>下载种子文件`)
		case "/confirm":
			posts.Add(1)
			if r.Method != "POST" || r.FormValue("id") != "one&two" {
				t.Error("confirmation fields lost")
			}
			http.Redirect(w, r, cdn.URL+"/download", 303)
		case "/other":
			fmt.Fprintf(w, `下载种子文件<form action="%s"><input name="key" value="private"></form>`, cdn.URL)
		case "/magnet":
			w.Header().Set("Location", magnet)
			w.WriteHeader(302)
		case "/unsafe":
			w.Header().Set("Content-Disposition", `attachment; filename="..%2Fescape.torrent"`)
			fmt.Fprint(w, torrent)
		case "/bad":
			fmt.Fprint(w, "d4:infod4:name4:Filmee")
		case "/rate":
			w.WriteHeader(429)
		case "/loop":
			http.Redirect(w, r, "/loop", 301)
		default:
			t.Error("unexpected request")
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	q := SiteTorrentRequest{Cookie: "session=fixture", UA: "test", Referer: srv.URL + "/detail", Headers: map[string]string{"Authorization": "fixture"}, Directory: dir}
	read := func(path string) (SiteTorrent, error) {
		q.URL = srv.URL + path
		return FetchSiteTorrent(t.Context(), q, nil)
	}
	first, err := read("/start")
	if err != nil || filepath.Base(first.Path) != "电影.torrent" || string(first.Content) != torrent || !slices.Equal(first.Files, []string{"Film.mkv"}) || first.Folder != "" {
		t.Fatal(first, err)
	}
	second, err := read("/start")
	if err != nil || first.Path == second.Path || posts.Load() != 2 || public.Load() != 2 {
		t.Fatal(second, err)
	}
	for _, p := range []string{first.Path, second.Path} {
		raw, err := os.ReadFile(p)
		if err != nil || string(raw) != torrent {
			t.Fatal(err)
		}
	}
	file, err := read("/unsafe")
	if err != nil || file.Path != filepath.Join(dir, "Film.mkv.torrent") {
		t.Fatal(file, err)
	}
	m, err := read("/magnet")
	if err != nil || m.Magnet != magnet || m.Path != "" {
		t.Fatal(m, err)
	}
	for _, url := range []string{"/bad", "/other", "/loop", "/rate"} {
		if _, err := read(url); err == nil {
			t.Fatal("accepted", url)
		} else if strings.Contains(err.Error(), "session=") {
			t.Fatal("leaked credentials")
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 3 || public.Load() != 2 {
		t.Fatal(files, err)
	}
}
