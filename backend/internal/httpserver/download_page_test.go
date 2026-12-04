package httpserver

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func TestClassicDownloadPage(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef01234567"
	other := strings.Repeat("b", 40)
	var calls []string
	failed := ""
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "metadata.test" {
			switch r.URL.Path {
			case "/3/search/movie":
				return jsonResponse(r, `{"page":1,"total_pages":1,"results":[{"id":101,"title":"Film","original_title":"Film","release_date":"2026-01-01"}]}`), nil
			case "/3/movie/101":
				return jsonResponse(r, `{"id":101,"title":"Film","original_title":"Film","release_date":"2026-01-01","genres":[],"poster_path":"/film.jpg"}`), nil
			}
		}
		if r.URL.Host != "page.test:8080" {
			t.Fatal("unexpected destination", r.URL)
		}
		switch r.URL.Path {
		case "/api/v2/auth/login":
			return jsonResponse(r, "Ok."), nil
		case "/api/v2/app/version":
			return jsonResponse(r, "v5.1.0"), nil
		case "/api/v2/torrents/info":
			return jsonResponse(r, fmt.Sprintf(`[{"hash":%q,"name":"file","progress":0.426,"tags":"NASTOOL"},{"hash":%q,"name":"Film.2026.1080p"}]`, hash, other)), nil
		case "/api/v2/torrents/start", "/api/v2/torrents/stop", "/api/v2/torrents/delete":
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			id := r.PostForm.Get("hashes")
			if r.Method != "POST" || r.PostForm.Get("deleteFiles") == "true" != strings.HasSuffix(r.URL.Path, "/delete") {
				t.Fatal(r.URL, r.PostForm)
			}
			calls = append(calls, r.URL.Path+" "+id)
			if id == failed {
				return jsonResponse(r, "Fails."), nil
			}
			return jsonResponse(r, "Ok."), nil
		}
		t.Fatal(r.URL)
		return nil, nil
	})
	dir := t.TempDir()
	mixed, _, token := nativeSiteFixtureAt(t, dir, transport)
	if err := config.NewStore(filepath.Join(dir, "config.yaml")).Update(map[string]any{"app.rmt_tmdbkey": "fixture", "app.tmdb_domain": "metadata.test"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "category.yaml"), []byte("movie: {}\ntv: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	pure, err := newHandler(config.Config{ApplicationConfigPath: filepath.Join(dir, "config.yaml"), DisableLegacy: true}, transport)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO DOWNLOADER(ID,ENABLED,TYPE,ONLY_NASTOOL,CONFIG) VALUES(8,1,'qbittorrent',1,'{"host":"page.test","port":8080}');
		INSERT INTO SYSTEM_DICT(TYPE,KEY,VALUE) VALUES('SystemConfig','DefaultDownloader','8');
		CREATE TABLE IF NOT EXISTS DOWNLOAD_HISTORY(ID INTEGER PRIMARY KEY,DOWNLOADER TEXT,DOWNLOAD_ID TEXT,TITLE TEXT,YEAR TEXT,SE TEXT,POSTER TEXT,DATE TEXT);
		INSERT INTO DOWNLOAD_HISTORY(DOWNLOADER,DOWNLOAD_ID,TITLE,YEAR,SE,POSTER) VALUES('8',?,'Show','2025','S01E02' ,'/poster');`, hash)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []http.Handler{mixed, pure} {
		call := func(token, cmd string, fields map[string]any, want int) map[string]any {
			t.Helper()
			data, _ := json.Marshal(map[string]any{"cmd": cmd, "data": fields})
			res := nativeJSONRequest(h, "POST", "/do", token, string(data))
			if res.Code != want {
				t.Fatal(cmd, res.Code, res.Body.String())
			}
			var out map[string]any
			if json.Unmarshal(res.Body.Bytes(), &out) != nil {
				t.Fatal(res.Body.String())
			}
			return out
		}
		calls = nil
		call("forged", "pt_remove", map[string]any{"id": hash}, 401)
		call(token, "pt_remove", map[string]any{"id": []string{hash, "all"}}, 400)
		if len(calls) > 0 {
			t.Fatal(calls)
		}
		rows := call(token, "get_downloading", map[string]any{}, 200)["result"].([]any)
		row := rows[0].(map[string]any)
		if len(rows) != 1 || row["name"] != "file" || row["title"] != "Show (2025) S01E02" || row["image"] != "/poster" || row["progress"] != 42.6 {
			t.Fatal(rows)
		}
		rows = call(token, "get_downloading", map[string]any{"id": 8, "force_list": "0"}, 200)["result"].([]any)
		if len(rows) != 2 || strings.TrimSpace(text(rows[1].(map[string]any)["title"])) != "Film (2026)" || rows[1].(map[string]any)["image"] != "https://image.tmdb.org/t/p/w500/film.jpg" {
			t.Fatal(rows)
		}
		for _, cmd := range []string{"pt_start", "pt_stop", "pt_remove"} {
			r := call(token, cmd, map[string]any{"id": hash}, 200)
			if r["retcode"] != float64(0) || r["id"] != hash {
				t.Fatal(r)
			}
		}
		if !slices.Equal(calls, []string{"/api/v2/torrents/start " + hash, "/api/v2/torrents/stop " + hash, "/api/v2/torrents/delete " + hash}) {
			t.Fatal(calls)
		}
		failed = other
		r := call(token, "pt_remove", map[string]any{"id": []string{hash, hash, other}}, 502)
		if len(calls) != 5 || len(r["applied"].([]any)) != 1 || r["id"] != other {
			t.Fatal(calls, r)
		}
		failed = ""
	}
}
