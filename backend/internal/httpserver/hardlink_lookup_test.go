package httpserver

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/database"
)

func TestHardlinkOriginalFormsAndCommand(t *testing.T) {
	h, token, path := nativeServicesFixture(t, "", nil, nil)
	base := filepath.Dir(path)
	if err := database.PrepareApplicationDatabases(base); err != nil {
		t.Fatal(err)
	}
	src, dst, ignored := filepath.Join(base, "src"), filepath.Join(base, "library"), filepath.Join(base, "not-linked")
	for _, d := range []string{src, dst, ignored} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(src, "Film.mkv")
	linked := filepath.Join(dst, "另一个名字.mkv")
	if err := os.WriteFile(source, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(source, linked); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO CONFIG_SYNC_PATHS(SOURCE,DEST,MODE,LOCATING,ENABLED) VALUES(?,?,'link',1,0),(?,?,'copy',0,1)", src, dst, ignored, dst); err != nil {
		t.Fatal(err)
	}
	baseURL := "/api/v1/sync/"
	lookup := func(endpoint, key, value string) map[string]any {
		t.Helper()
		reply := decodeCacheReply(t, performFormRequest(h, baseURL+endpoint, token, url.Values{key: {value}}), 200)
		if reply["success"] != true {
			t.Fatal(reply)
		}
		return reply["data"].(map[string]any)["data"].(map[string]any)
	}
	file := lookup("file/hardlinks", "filepath", source)
	links := file["hardlinks"].([]any)
	if file["direction"] != "→" || len(links) != 1 || links[0].([]any)[1] != filepath.ToSlash(linked) {
		t.Fatal(file)
	}
	dir := lookup("directory/hardlink", "dirpath", filepath.Join(dst, "sub"))
	if dir["direction"] != "←" || dir["hardlink"] != src || dir["locating"] != true {
		t.Fatal(dir)
	}
	dir = lookup("directory/hardlink", "dirpath", ignored)
	if dir["direction"] != "" || len(dir["hardlink"].([]any)) != 0 {
		t.Fatal(dir)
	}
	if w := performFormRequest(h, baseURL+"file/hardlinks", "bad", url.Values{"filepath": {source}}); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := performFormRequest(h, baseURL+"directory/hardlink", token, url.Values{}); w.Code != 400 {
		t.Fatal(w.Code)
	}
	payload := func(action string, fields map[string]any) string {
		b, _ := json.Marshal(map[string]any{"cmd": action, "data": fields})
		return string(b)
	}
	for _, byPath := range []bool{false, true} {
		reply := decodeCacheReply(t, nativeJSONRequest(h, "POST", "/do", token, payload(findHardlinks, map[string]any{"dir": dst, "files": []string{source}, "byPath": byPath})), 200)
		key := filepath.Base(source)
		if byPath {
			key = source
		}
		if reply["data"].(map[string]any)[key].([]any)[0].(map[string]any)["file"] != filepath.ToSlash(linked) {
			t.Fatal(reply)
		}
	}
	var out bytes.Buffer
	b, _ := json.Marshal(hardlinkFields{Folders: []string{src, dst, ignored}})
	if err := HardlinkCommand(t.Context(), filepath.Join(base, "config.yaml"), "folder-markers", bytes.NewReader(b), &out); err != nil {
		t.Fatal(err)
	}
	var markers map[string]struct {
		Direction string
		Exact     bool
	}
	if err := json.Unmarshal(out.Bytes(), &markers); err != nil || len(markers) != 2 || markers[src].Direction != "→" || !markers[dst].Exact {
		t.Fatal(markers, err)
	}
}
