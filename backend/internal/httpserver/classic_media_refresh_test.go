package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/mediaserver"
)

func TestClassicMediaRefreshListener(t *testing.T) {
	t.Setenv("NASTOOL_DISABLE_LEGACY", "false")
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE SYSTEM_DICT(ID INTEGER PRIMARY KEY,TYPE TEXT,KEY TEXT,VALUE TEXT);
	INSERT INTO SYSTEM_DICT(TYPE,KEY,VALUE) VALUES('SystemConfig','UserInstalledPlugins','["LibraryRefresh"]'),('SystemConfig','plugin.LibraryRefresh','{}')`); err != nil {
		t.Fatal(err)
	}
	var posts atomic.Int32
	var refuse atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "fixture-key" {
			t.Error("incorrect credentials")
		}
		switch {
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/System/Info"):
			fmt.Fprint(w, `{"Id":"server-1"}`)
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/Items"):
			fmt.Fprint(w, `{"Items":[{"Id":"321","Name":"Fixture","ProductionYear":2026}],"TotalRecordCount":1}`)
		case r.Method == "POST" && (strings.HasSuffix(r.URL.Path, "/Library/Refresh") || strings.HasSuffix(r.URL.Path, "/Items/321/Refresh")):
			posts.Add(1)
			var n int
			if err := db.QueryRow("SELECT COUNT(*) FROM GO_CLASSIC_REFRESH_TARGETS WHERE STATE='intent'").Scan(&n); err != nil || n != 1 {
				t.Error("missing send intent", n, err)
			}
			if refuse.Load() {
				http.Error(w, "fixture failure", 503)
				return
			}
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	writeConfig := func(key string) {
		b, _ := json.Marshal(map[string]any{"media": map[string]string{"media_server": "emby"}, "emby": map[string]string{"host": server.URL, "api_key": key}})
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig("fixture-key")
	in, write := io.Pipe()
	read, out := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := ClassicMediaRefreshCommand(context.Background(), path, strings.Repeat("c", 32), in, out)
		out.CloseWithError(err)
		done <- err
	}()
	defer read.Close()
	defer in.Close()
	defer write.Close()
	enc, dec := json.NewEncoder(write), json.NewDecoder(read)
	settings := map[string]any{"enable": true}
	save := func() {
		b, _ := json.Marshal(settings)
		if _, err := db.Exec("UPDATE SYSTEM_DICT SET VALUE=? WHERE KEY='plugin.LibraryRefresh'", string(b)); err != nil {
			t.Fatal(err)
		}
	}
	save()
	q := classicRefreshEvent{Type: "transfer.finished", Settings: settings, Item: &mediaserver.RefreshItem{Type: "电影", Title: "Fixture", Year: "2026", TargetRoot: "/lib", TargetPath: "/lib/M.mkv"}}
	id := func(i int) string { return fmt.Sprintf("%032x", i) }
	send := func(i int, want string) {
		t.Helper()
		q.ID = id(i)
		if err := enc.Encode(q); err != nil {
			t.Fatal(err)
		}
		var result string
		if err := dec.Decode(&result); err != nil || result != want {
			t.Fatalf("expected %s, got %q, %v", want, result, err)
		}
	}
	wait := func(i int, want string) {
		t.Helper()
		until := time.Now().Add(5 * time.Second)
		var state string
		for {
			err := db.QueryRow("SELECT STATE FROM GO_CLASSIC_REFRESH_EVENTS WHERE ID=?", id(i)).Scan(&state)
			if err == nil && state == want {
				return
			}
			if time.Now().After(until) {
				t.Fatal(state, want, err)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	send(1, "unchanged")
	q.Item.Type = "电视剧"
	send(2, "accepted")
	send(2, "accepted")
	q.Item = nil
	send(3, "unconfirmed")
	q.Type = "refresh.mediaserver"
	send(3, "accepted")
	refuse.Store(true)
	send(4, "uncertain")
	send(4, "uncertain")
	refuse.Store(false)
	if posts.Load() != 3 {
		t.Fatal("incorrect immediate count", posts.Load())
	}
	settings["delay"] = "3000000000"
	save()
	send(10, "unconfirmed")
	settings["delay"] = "1.9"
	save()
	send(5, "queued")
	send(5, "queued")
	wait(5, "accepted")
	send(6, "queued")
	writeConfig("changed-key")
	wait(6, "blocked")
	writeConfig("fixture-key")
	send(7, "queued")
	if _, err := db.Exec("UPDATE GO_CLASSIC_REFRESH_EVENTS SET ITEM='{}' WHERE ID=?", id(7)); err != nil {
		t.Fatal(err)
	}
	wait(7, "blocked")
	send(8, "queued")
	if _, err := db.Exec("UPDATE SYSTEM_DICT SET VALUE='[]' WHERE KEY='UserInstalledPlugins'"); err != nil {
		t.Fatal(err)
	}
	wait(8, "blocked")
	if _, err := db.Exec(`UPDATE SYSTEM_DICT SET VALUE='["LibraryRefresh"]' WHERE KEY='UserInstalledPlugins'`); err != nil {
		t.Fatal(err)
	}
	send(9, "queued")
	write.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not stop")
	}
	wait(9, "canceled")
	if posts.Load() != 4 {
		t.Fatal("unexpected repeated or widened scan", posts.Load())
	}
}
