package httpserver

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/builtinindexer"
	"github.com/0xforee/nas-tools/backend/internal/database"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
)

func TestBrushPreparedDirectoriesAndPartialBudgetPath(t *testing.T) {
	local := t.TempDir()
	dirs := []brushDirectory{
		{Type: "电影", Category: "动画", SavePath: "/animation", LocalPath: local, Label: "cartoons"},
		{Type: "电影", SavePath: "/remote", LocalPath: local, Label: "films"},
		{Type: "电视剧", SavePath: "/shows", Label: "shows"},
	}
	media := brushMediaInput{Type: "电影", Category: "动作"}
	file := builtinindexer.SiteTorrent{Folder: "Film", Files: []string{"one.mkv", "two.mkv"}}
	q := brushSubmitRequest{}
	if err := q.selectDirectory("", media, dirs, file); err != nil || q.Directory != "/remote" || q.Category != "films" || q.LocalDir != local || q.SavePath == nil || *q.SavePath != filepath.Join(local, "Film") {
		t.Fatal(q, err)
	}
	q = brushSubmitRequest{Brush: brushDownloadRequest{Size: math.MaxInt64}}
	if err := q.selectDirectory("", media, dirs, file); err != nil || q.Directory != "" || q.SavePath != nil {
		t.Fatal(q, err)
	}
	q.Brush.Partial = true
	if err := q.selectDirectory("", media, dirs, file); err != nil || q.LocalDir != local || q.Directory != "/remote" {
		t.Fatal(q, err)
	}
	q = brushSubmitRequest{}
	if err := q.selectDirectory("/remote/nested", media, dirs, builtinindexer.SiteTorrent{Files: []string{"Film.mkv"}}); err != nil || q.LocalDir != filepath.Join(local, "nested") || q.Category != "" || q.SavePath == nil || *q.SavePath != filepath.Join(local, "nested", "Film.mkv") {
		t.Fatal(q, err)
	}
	q = brushSubmitRequest{}
	if err := q.selectDirectory("/remoteX", media, dirs, builtinindexer.SiteTorrent{}); err != nil || q.LocalDir != "/remoteX" || q.SavePath != nil {
		t.Fatal(q, err)
	}
	q = brushSubmitRequest{}
	if err := q.selectDirectory("/remote", media, dirs, builtinindexer.SiteTorrent{Files: []string{"../outside"}}); err == nil {
		t.Fatal("accepted unsafe path")
	}
}

func TestBrushReservedProfileStillMatchesPreparedDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := database.PrepareApplicationDatabases(dir); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(brushReceiptSchema + `
	INSERT INTO CONFIG_SITE(ID,RSSURL,INCLUDE) VALUES(2,'feed','S');
	INSERT INTO DOWNLOADER(ID,NAME,ENABLED,TYPE,CONFIG,DOWNLOAD_DIR) VALUES(8,'fixture',1,'aria2','{}','[]');
	INSERT INTO SITE_BRUSH_TASK(ID,SITE,STATE,DOWNLOADER) VALUES(7,'2','Y','8');`); err != nil {
		t.Fatal(err)
	}
	item, err := downloaderconfig.GetIn(t.Context(), db, 8)
	if err != nil {
		t.Fatal(err)
	}
	q := brushDownloadRequest{TaskID: 7, SiteID: 2, FeedURL: "feed", Downloader: "8", Title: "Film", Enclosure: "fixture", Size: 8, profile: &item}
	if _, err = db.Exec(`UPDATE DOWNLOADER SET DOWNLOAD_DIR='[{"save_path":"/new"}]' WHERE ID=8`); err != nil {
		t.Fatal(err)
	}
	if token, err := reserveBrushDownload(t.Context(), db, q, nil); err != nil || token != "" {
		t.Fatal(token, err)
	}
	if _, err = db.Exec("UPDATE DOWNLOADER SET DOWNLOAD_DIR='[]' WHERE ID=8"); err != nil {
		t.Fatal(err)
	}
	if token, err := reserveBrushDownload(t.Context(), db, q, nil); err != nil || token == "" {
		t.Fatal(token, err)
	}
}

func TestBrushScanPreparesAndSubmitsAfterIdentification(t *testing.T) {
	dir := t.TempDir()
	if err := database.PrepareApplicationDatabases(dir); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, []byte("app: {user_agent: fixture}"), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const magnet = "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	var adds atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed":
			fmt.Fprintf(w, "<rss><channel><item><title>Film</title><link>%s</link></item></channel></rss>", magnet)
		case "/jsonrpc":
			var rpc struct {
				ID     string
				Method string
				Params []json.RawMessage
			}
			if err := json.NewDecoder(r.Body).Decode(&rpc); err != nil || rpc.Method != "aria2.addUri" || len(rpc.Params) != 2 || !strings.Contains(string(rpc.Params[0]), magnet) || !strings.Contains(string(rpc.Params[1]), "/movies") {
				t.Error(rpc, err)
				return
			}
			adds.Add(1)
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%q,"result":"aaaaaaaaaaaaaaaa"}`, rpc.ID)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer site.Close()
	addr, err := url.Parse(site.URL)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO CONFIG_SITE(ID,NAME,RSSURL,INCLUDE,COOKIE) VALUES(2,'fixture',?,'S','test')", site.URL+"/feed")
	exec(`INSERT INTO DOWNLOADER(ID,NAME,TYPE,CONFIG,DOWNLOAD_DIR,ENABLED) VALUES(8,'fixture','aria2',?,'[{"type":"电影","save_path":"/movies"}]',1)`, fmt.Sprintf(`{"host":%q,"port":%q}`, addr.Hostname(), addr.Port()))
	exec("INSERT INTO SITE_BRUSH_TASK(ID,SITE,DOWNLOADER,STATE,RSS_RULE) VALUES(7,'2','8','Y','{}')")
	const start = "{\"taskID\":7,\"generation\":\"0123456789abcdef0123456789abcdef\",\"prepare\":true}\n"
	run := func(reply string, want string) {
		t.Helper()
		var out bytes.Buffer
		if err := BrushScanCommand(t.Context(), cfg, "", strings.NewReader(start+reply), &out); err != nil || !strings.Contains(out.String(), want) {
			t.Fatalf("%v %s", err, out.String())
		}
	}
	run("{\"index\":1,\"media\":null}\n", `"count":0`)
	if adds.Load() != 0 {
		t.Fatal("submitted without recognition response")
	}
	run("{\"index\":1,\"media\":{\"type\":\"电影\"}}\n", `"count":1`)
	run("", `"count":0`)
	var n int
	if err = db.QueryRow("SELECT COUNT(*) FROM SITE_BRUSH_TORRENTS WHERE DOWNLOAD_ID='aaaaaaaaaaaaaaaa'").Scan(&n); err != nil || n != 1 || adds.Load() != 1 {
		t.Fatal(n, adds.Load(), err)
	}
}
