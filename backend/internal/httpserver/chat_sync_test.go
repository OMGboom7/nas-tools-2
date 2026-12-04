//go:build linux || darwin

package httpserver

import (
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/notificationconfig"
)

func TestChatDirectorySyncFrozenBatchAndRemoteConfirmation(t *testing.T) {
	for _, mode := range []string{"copy", "rclonecopy", "miniocopy"} {
		t.Run(mode, func(t *testing.T) {
			f, source, library, _ := organizationFixture(t)
			cfg := config.Config{ApplicationConfigPath: f.path, DisableLegacy: true}
			dest := library
			if mode == "rclonecopy" {
				api, logical, physical := remoteAutomationHTTP(t, f)
				dest, library = logical, physical
				cfg.RcloneBinary, cfg.RcloneConfigFile = api.rclone.Binary, api.rclone.ConfigFile
			}
			read := func(rel string) string { b, _ := os.ReadFile(filepath.Join(library, rel)); return string(b) }
			if mode == "miniocopy" {
				store, sc := minioHTTP(t, f)
				cfg = sc
				dest = "/bucket/library"
				read = func(rel string) string {
					b, _ := store.Get(strings.TrimPrefix(filepath.Join(dest, rel), "/"))
					return string(b)
				}
			}
			restart := func() {
				t.Helper()
				var err error
				f.handler, err = buildHandler(cfg, f.transport, &f.runner)
				if err != nil {
					t.Fatal(err)
				}
			}
			restart()
			ctx := t.Context()
			if _, err := f.runner.siteSignin.channels.Save(ctx, notificationconfig.Channel{Name: "Fixture", Type: "synologychat", Enabled: 1, Interactive: 1, Switches: "[]", Config: `{"token":"fixture","webhook_url":"http://fixture.test/bot"}`}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := f.runner.siteSignin.remoteControl(ctx); err != nil {
				t.Fatal(err)
			}
			post := func(id, user, command string, want int) {
				t.Helper()
				body := url.Values{"token": {"fixture"}, "user_id": {user}, "username": {"fixture"}, "post_id": {id}, "text": {command}, "timestamp": {strconv.FormatInt(time.Now().Unix(), 10)}}
				w := httptest.NewRecorder()
				f.handler.ServeHTTP(w, httptest.NewRequest("POST", "/synology?apikey=native-services-secret", strings.NewReader(body.Encode())))
				if w.Code != want {
					t.Fatal(w.Code, w.Body.String())
				}
			}
			tick := func() {
				t.Helper()
				if err := chatJobs["/rst"].tick(ctx, f.runner.siteSignin); err != nil {
					t.Fatal(err)
				}
			}
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := f.db.Exec(q, args...); err != nil {
					t.Fatal(err)
				}
			}
			count := func(q string, want int) {
				t.Helper()
				var n int
				if err := f.db.QueryRow(q).Scan(&n); err != nil || n != want {
					t.Fatal(q, n, want, err)
				}
			}
			direct := t.TempDir()
			directTarget := t.TempDir()
			organizationFile(t, direct, "nested/keep.txt")
			organizationFile(t, source, "Movie.2026.1080p.mkv")
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(filepath.Join(source, "Movie.2026.1080p.mkv"), old, old); err != nil {
				t.Fatal(err)
			}
			exec(`INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,DEST,MODE,RENAME,ENABLED) VALUES
				(7,?,?,?,1,1),(8,?,?,'copy',0,1),(9,?,?,'copy',0,0)`, source, dest, mode, direct, directTarget, t.TempDir(), t.TempDir())
			post("changed", "7", "/rst", 200)
			exec("UPDATE CONFIG_SYNC_PATHS SET NOTE='updated' WHERE ID=8")
			tick()
			count("SELECT count(*) FROM GO_CHAT_SYNC WHERE STATE='cancelled'", 1)
			post("run", "7", "/rst", 200)
			post("run", "7", "/rst", 200)
			restart()
			tick()
			if mode != "copy" {
				var id, body string
				if err := f.db.QueryRow("SELECT ID FROM GO_CHAT_SYNC WHERE STATE='needs_review'").Scan(&id); err != nil {
					t.Fatal(err)
				}
				if err := f.db.QueryRow("SELECT BODY FROM GO_BUSINESS_EVENTS WHERE KIND='chat_sync_review'").Scan(&body); err != nil || !strings.Contains(body, chatSyncPrefix+id) {
					t.Fatal(body, err)
				}
				if _, err := os.Stat(filepath.Join(directTarget, "nested/keep.txt")); !os.IsNotExist(err) {
					t.Fatal("direct part ran before admission", err)
				}
				confirm := chatSyncPrefix + id
				post("foreign", "9", confirm, 403)
				post("approval", "7", confirm, 200)
				post("approval", "7", confirm, 200)
				restart()
				tick()
				post("approval", "7", confirm, 200)
			}
			count("SELECT count(*) FROM GO_CHAT_SYNC WHERE STATE='finished'", 1)
			count("SELECT count(*) FROM TRANSFER_HISTORY", 1)
			count("SELECT count(*) FROM SYNC_HISTORY", 1)
			count("SELECT count(*) FROM TRANSFER_BLACKLIST", 1)
			if b, err := os.ReadFile(filepath.Join(directTarget, "nested/keep.txt")); err != nil || string(b) != "original-media" {
				t.Fatal(string(b), err)
			}
			var base, name string
			if err := f.db.QueryRow("SELECT DEST_PATH,DEST_FILENAME FROM TRANSFER_HISTORY LIMIT 1").Scan(&base, &name); err != nil {
				t.Fatal(err)
			}
			historyRoot := dest
			if mode == "copy" {
				var err error
				historyRoot, err = filepath.EvalSymlinks(dest)
				if err != nil {
					t.Fatal(err)
				}
			}
			rel, err := filepath.Rel(historyRoot, filepath.Join(base, name))
			if err != nil || !filepath.IsLocal(rel) || read(rel) != "original-media" {
				t.Fatal("published media", base, name, rel, err)
			}
			organizationFile(t, direct, "after.txt")
			post("run", "7", "/rst", 200)
			tick()
			if _, err := os.Stat(filepath.Join(directTarget, "after.txt")); !os.IsNotExist(err) {
				t.Fatal("replayed scan", err)
			}
			if mode == "rclonecopy" {
				post("new-scan", "7", "/rst", 200)
				tick()
				var id string
				if err := f.db.QueryRow("SELECT ID FROM GO_CHAT_SYNC WHERE STATE='needs_review'").Scan(&id); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(cfg.RcloneConfigFile, []byte("[NASTOOL]\ntype=alias\nremote="+t.TempDir()+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
				post("changed-account", "7", chatSyncPrefix+id, 200)
				tick()
				count("SELECT count(*) FROM GO_CHAT_SYNC WHERE STATE='cancelled'", 2)
				count("SELECT count(*) FROM SYNC_HISTORY", 1)
				if _, err := os.Stat(filepath.Join(directTarget, "after.txt")); !os.IsNotExist(err) {
					t.Fatal("sync ran after account change", err)
				}
			}
		})
	}
}
