package httpserver

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
)

func trackerSubArchive(t *testing.T, files map[string]string) string {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, data := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestClassicTrackerSubtitleDownload(t *testing.T) {
	dir := t.TempDir()
	sites, err := siteconfig.Open(filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sites.Close()
	site, err := sites.Upsert(t.Context(), siteconfig.Site{Name: "fixture", SignURL: "https://tracker.test/login", Cookie: "fixture=1", Note: `{"subtitle":"Y","ua":"Fixture Browser","limit_seconds":5}`})
	if err != nil {
		t.Fatal(err)
	}
	page := `<table><tr><td class="rowhead">名称</td><td><a href="/ignored">别的文件</a></td></tr><tr><td class="rowhead">字幕</td><td><a href="archive.zip">1</a><a href="archive.zip">2</a></td><td><b><a href="/direct">3</a></b></td></tr></table>`
	archive := trackerSubArchive(t, map[string]string{"language/Episode.en.ass": "first", "nested/Other.ssa": "other", "cover.jpg": "ignore"})
	calls := 0
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "tracker.test" || r.Header.Get("Cookie") != site.Cookie || r.UserAgent() != "Fixture Browser" {
			t.Fatal(r.URL, r.UserAgent())
		}
		var body string
		h := http.Header{}
		switch r.URL.Path {
		case "/detail/item":
			body = page
		case "/direct":
			body = "plain"
			h.Set("Content-Disposition", `attachment; filename*=UTF-8''%E5%AD%97%E5%B9%95.srt`)
		case "/archive.zip":
			body = archive
		default:
			t.Fatal(r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	job := siteSubtitleJob{Site: site.ID, Page: "https://tracker.test/detail/item", Directory: filepath.Join(dir, "downloads"), Folder: "Season"}
	if err := job.download(t.Context(), sites, nil, transport); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(job.Directory, job.Folder)
	for name, want := range map[string]string{"Episode.ass": "first", "Other.ssa": "other", "字幕.srt": "plain"} {
		data, err := os.ReadFile(filepath.Join(dest, name))
		if err != nil || string(data) != want {
			t.Fatal(name, string(data), err)
		}
	}
	entries, err := os.ReadDir(dest)
	if err != nil || len(entries) != 3 {
		t.Fatal(entries, err)
	}
	if err := job.download(t.Context(), sites, nil, transport); err != nil || calls != 3 {
		t.Fatal("site limit", calls, err)
	}

	site.Note = `{"subtitle":"Y","ua":"Fixture Browser"}`
	if _, err = sites.Upsert(t.Context(), site); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dest, "字幕.srt"), []byte("local edit"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = job.download(t.Context(), sites, nil, transport); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dest, "字幕.srt"))
	if err != nil || string(data) != "local edit" {
		t.Fatal(string(data), err)
	}
	site.Note = `{"subtitle":"N"}`
	if _, err = sites.Upsert(t.Context(), site); err != nil {
		t.Fatal(err)
	}
	if err = job.download(t.Context(), sites, nil, transport); err != nil || calls != 6 {
		t.Fatal("disabled", calls, err)
	}
}

func TestClassicTrackerSubtitleFileBoundaries(t *testing.T) {
	for _, bad := range []string{"../escape.srt", "/absolute.ass", "C:/escape.ssa"} {
		_, err := siteSubtitleFiles([]byte(trackerSubArchive(t, map[string]string{bad: "text"})), "", &url.URL{Path: "/archive.zip"})
		if err == nil {
			t.Fatal(bad)
		}
	}
	if _, err := siteSubtitleFiles([]byte("plain"), `attachment; filename="../unsafe.srt"`, &url.URL{Path: "/item"}); err == nil {
		t.Fatal("invalid attachment name")
	}
	base := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(base, "movie")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := (siteSubtitleJob{Directory: base, Folder: "movie"}).openDestination(); err == nil {
		t.Fatal("followed existing symlink")
	}
}

func TestClassicTrackerSubtitleOriginAndRedirects(t *testing.T) {
	ctx := context.Background()
	page, _ := url.Parse("https://tracker.test/details")
	to, _ := url.Parse("https://cdn.test/files/episode.srt")
	session := newSubtitleSiteSession(page, "test=1", "fixture", roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Cookie") != "test=1" {
			t.Fatal("tracker session absent")
		}
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {to.String()}}, Body: http.NoBody, Request: r}, nil
	}))
	defer session.close()
	received := 0
	session.external.RegisterProtocol("https", roundTripFunc(func(r *http.Request) (*http.Response, error) {
		received++
		if r.URL.Host != "cdn.test" || r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" {
			return nil, errors.New("private tracker headers on CDN request")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("cdn")), Request: r}, nil
	}))
	if _, _, err := session.get(ctx, page, 1024, true); err == nil || received != 0 {
		t.Fatal("detail page left original site")
	}
	data, _, err := session.get(ctx, page, 1024, false)
	if err != nil || string(data) != "cdn" || received != 1 {
		t.Fatal(string(data), err, received)
	}
	for _, ip := range []string{"127.0.0.1", "10.1.1.1", "169.254.169.254", "::1", "::ffff:192.168.1.20", "64:ff9b::a00:1", "2002:7f00:1::", "100.64.0.1"} {
		if publicSubtitleAddress(netip.MustParseAddr(ip)) {
			t.Fatal(ip)
		}
	}
	if !publicSubtitleAddress(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("public address rejected")
	}
}
