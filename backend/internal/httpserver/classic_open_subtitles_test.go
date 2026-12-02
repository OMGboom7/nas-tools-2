package httpserver

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/browserruntime"
	"github.com/0xforee/nas-tools/backend/internal/opensubtitles"
)

func TestClassicOpenSubtitleDelivery(t *testing.T) {
	for _, mode := range []string{"movie", "browser", "series", "disc", "replaced", "disabled", "quota", "missing"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			db, err := sql.Open("sqlite", filepath.Join(dir, "user.db")+"?_pragma=busy_timeout(5000)&_txlock=immediate")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			_, err = db.Exec(`CREATE TABLE SYSTEM_DICT(ID INTEGER PRIMARY KEY,TYPE TEXT,KEY TEXT,VALUE TEXT);
			INSERT INTO SYSTEM_DICT(TYPE,KEY,VALUE) VALUES('SystemConfig','UserInstalledPlugins','["OpenSubtitles"]'),('SystemConfig','plugin.OpenSubtitles','{"enable":true}')`)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "config.yaml")
			if err = os.WriteFile(path, []byte("app:\n  user_agent: fixture-agent\n"), 0600); err != nil {
				t.Fatal(err)
			}
			e := classicOpenSubtitle{path: path, ID: strings.Repeat("a", 32), File: filepath.Join(dir, "Movie"), Extension: ".mkv", Name: "Movie", Year: "2026", MediaType: "电影"}
			if mode == "browser" {
				engine := browserruntime.New("auto")
				if !engine.Available() {
					t.Skip("Chromium unavailable")
				}
				e.renderer = engine
			}
			if mode == "series" {
				e.MediaType = "电视剧"
				e.IMDb = "tt123"
				e.Seasons = []int{1}
				e.Episodes = []int{2}
			}
			witness := e.File + e.Extension
			base := e.File + ".chi.zh-cn"
			if mode == "disc" {
				e.File = filepath.Join(dir, "custom")
				e.Bluray = true
				e.Extension = ""
				base = e.File + ".chi"
				witness = filepath.Join(dir, "BDMV", "index.bdmv")
				if err = os.Mkdir(filepath.Dir(witness), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err = os.WriteFile(witness, []byte("fixture video"), 0600); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(base+".ass", []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			zip := openZIP(t)
			transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				if r.URL.Host != "www.opensubtitles.org" || r.Method != "GET" || r.Header.Get("User-Agent") != "fixture-agent" {
					t.Errorf("unexpected request %s, agent %s", r.URL, r.Header.Get("User-Agent"))
				}
				header := http.Header{}
				var data []byte
				code := 200
				switch {
				case strings.Contains(r.URL.Path, "/zh/search/"):
					html := `<table id="search_results"><tbody>`
					if mode == "series" {
						html += `<tr><td><span id="season-1"><a><b>Season 1</b></a></span></td></tr>
					<tr><td><span itemprop="episodeNumber">1</span><a href="/download/wrong">wrong</a></td></tr>
					<tr><td><span itemprop="episodeNumber">2</span><a href="/download/1">ok</a></td></tr>`
					} else if mode != "missing" {
						html += `<tr><td><strong><a class="bnone">Movie (2026)</a></strong></td><td></td><td></td><td></td><td><a href="/download/1">zip</a></td></tr>`
					}
					data = []byte(html + "</tbody></table>")
					header.Set("Content-Type", "text/html")
					if mode == "replaced" {
						if err = os.Rename(witness, witness+".old"); err != nil {
							t.Fatal(err)
						}
						if err = os.WriteFile(witness, []byte("new"), 0600); err != nil {
							t.Fatal(err)
						}
					}
					if mode == "disabled" {
						if _, err = db.Exec("UPDATE SYSTEM_DICT SET VALUE='[]' WHERE KEY='UserInstalledPlugins'"); err != nil {
							t.Fatal(err)
						}
					}
					if mode == "quota" {
						code = 429
					}
				case r.URL.Path == "/download/1":
					data = zip
				default:
					t.Errorf("unexpected path %s", r.URL)
					code = 404
				}
				return &http.Response{Request: r, StatusCode: code, Header: header, Body: io.NopCloser(bytes.NewReader(data))}, nil
			})
			want := "completed"
			switch mode {
			case "missing":
				want = "not_found"
			case "replaced", "disabled", "quota":
				want = "uncertain"
			}
			s, err := e.Deliver(t.Context(), db, transport)
			if err != nil || s != want {
				t.Fatalf("state %s, want %s, error %v", s, want, err)
			}
			hits := calls.Load()
			if want == "completed" && hits < 2 || want != "completed" && hits != 1 {
				t.Fatalf("requests %d", hits)
			}
			got, err := os.ReadFile(base + ".srt")
			if want == "completed" && (err != nil || string(got) != "original Chinese subtitle\n") || want != "completed" && !os.IsNotExist(err) {
				t.Fatal(string(got), err)
			}
			got, err = os.ReadFile(base + ".ass")
			if err != nil || string(got) != "original" {
				t.Fatal("overwrote existing subtitle")
			}
			if mode == "disabled" {
				want = "inactive"
			}
			s, err = e.Deliver(t.Context(), db, transport)
			if err != nil || s != want || calls.Load() != hits {
				t.Fatal("replay", s, err)
			}
			if mode != "disabled" {
				e.File += "other"
				if _, err = e.Deliver(t.Context(), db, transport); !errors.Is(err, opensubtitles.ErrState) {
					t.Fatal("conflicting replay", err)
				}
			}
		})
	}
}

func TestClassicOpenSubtitleSiblingRace(t *testing.T) {
	path := t.TempDir()
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	const name = "video.chi.zh-cn.srt"
	for i := 0; i < 2; i++ {
		calls := 0
		err = classicPublishSubtitle(root, dir, name, []byte("new"), func() error {
			calls++
			if calls == 2 {
				if i == 0 {
					return context.Canceled
				}
				return os.WriteFile(filepath.Join(path, name), []byte("racing writer"), 0600)
			}
			return nil
		})
		if i == 0 && !errors.Is(err, context.Canceled) || i == 1 && err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join(path, name))
	if err != nil || string(b) != "racing writer" {
		t.Fatalf("published %q, error %v", b, err)
	}
	entries, err := os.ReadDir(path)
	if err != nil || len(entries) != 1 {
		t.Fatal("pending staging files", entries, err)
	}
}
