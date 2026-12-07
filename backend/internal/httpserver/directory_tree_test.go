package httpserver

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/database"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
)

func TestDirectoryTreeClassicAndReact(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "Downloads+100%2F"), filepath.Join(root, "Films & TV")
	child := filepath.Join(src, "season 1")
	for _, p := range []string{child, dst} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(src, "A&B.mkv")
	if err := os.WriteFile(file, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	dl := &downloaderconfig.Downloader{Name: "Fixture", Type: "qbittorrent", Enabled: 1, Config: "{}", DownloadDir: `[{"save_path":"/download","container_path":` + strconv.Quote(src) + `}]`}
	h, token, path := nativeServicesFixture(t, "media:\n  movie_path: ["+strconv.Quote(dst)+"]\n", dl, nil)
	if err := database.PrepareApplicationDatabases(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO CONFIG_SYNC_PATHS(SOURCE,DEST,MODE,LOCATING,ENABLED) VALUES(?,?,'link',1,1)", src, dst); err != nil {
		t.Fatal(err)
	}
	get := func(dir, flag, auth string, jsonView bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("POST", "/dirlist", strings.NewReader(url.Values{"dir": {dir}, "onlyFolders": {flag}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", auth)
		if jsonView {
			req.Header.Set("Accept", "application/json")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := get(root, "", "", false); w.Code != http.StatusUnauthorized {
		t.Fatal(w.Code)
	}
	rows := func(dir, flag string) []directoryTreeEntry {
		t.Helper()
		w := get(dir, flag, token, true)
		var res struct{ Data []directoryTreeEntry }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return res.Data
	}
	for _, group := range []string{"*SYNC-FOLDERS*", "*DOWNLOAD-FOLDERS*", "*MEDIA-FOLDERS*"} {
		entries := rows(group, "true")
		want := 1
		if group == "*SYNC-FOLDERS*" {
			want = 2
		}
		if len(entries) != want {
			t.Fatal(group, entries)
		}
		for _, entry := range entries {
			source := entry.Path == filepath.ToSlash(src)+"/"
			if !entry.Exact || !entry.Locating || !entry.Directory || (source && (entry.Direction != "→" || entry.RootType != "download" || entry.Peer != filepath.ToSlash(dst))) || (!source && (entry.Direction != "←" || entry.RootType != "media" || entry.Peer != filepath.ToSlash(src))) {
				t.Fatal(entry)
			}
		}
	}
	encoded := url.PathEscape(url.PathEscape(filepath.ToSlash(src)))
	for _, dir := range []string{encoded, filepath.ToSlash(src) + "/", filepath.ToSlash(file)} {
		all := rows(dir, "false")
		if len(all) != 2 || all[0].Name != "A&B.mkv" || all[0].Directory || all[1].Exact || all[1].Peer != "" || all[1].Direction != "→" {
			t.Fatal(dir, all)
		}
		if only := rows(dir, "true"); len(only) != 1 || only[0].Name != "season 1" {
			t.Fatal(only)
		}
	}
	w := get("*SYNC-FOLDERS*", "true", token, false)
	for _, needle := range []string{`class="jqueryFileTree"`, "sync-src auto-locate", "sync-dest auto-locate", "media-folder", "download-folder", `data-direction="→"`, "Films &amp; TV", "data-jump="} {
		if !strings.Contains(w.Body.String(), needle) {
			t.Fatalf("missing %q in %s", needle, w.Body.String())
		}
	}
	w = get(src, "false", token, false)
	if !strings.Contains(w.Body.String(), "A&amp;B.mkv") || !strings.Contains(w.Body.String(), "ext_mkv") || strings.Contains(w.Body.String(), "link-direction") {
		t.Fatal(w.Body.String())
	}
}
