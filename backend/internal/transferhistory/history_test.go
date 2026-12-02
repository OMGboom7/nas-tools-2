package transferhistory

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"path/filepath"
	"sync"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/database"
)

type fixture struct {
	db   *sql.DB
	path string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	dir := t.TempDir()
	if err := database.PrepareApplicationDatabases(dir); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return fixture{db, filepath.Join(dir, "config.yaml")}
}

func (f fixture) exec(t *testing.T, s string) {
	t.Helper()
	if _, err := f.db.Exec(s); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) call(t *testing.T, op string, q request) any {
	t.Helper()
	raw, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := Command(context.Background(), f.path, op, bytes.NewReader(raw), &output); err != nil {
		t.Fatal(op, err)
	}
	var result any
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func (f fixture) count(t *testing.T, from string, want int) {
	t.Helper()
	var got int
	if err := f.db.QueryRow("SELECT COUNT(*) FROM " + from).Scan(&got); err != nil || got != want {
		t.Fatalf("%s: got %d, want %d: %v", from, got, want, err)
	}
}

func example() request {
	title, se, id := "影片", "S01E02", int64(19)
	return request{RecordInput: RecordInput{Path: "/stage/folder/../film.mkv", Target: "/library/./film.mkv", Dest: "/library/", Mode: "复制", Type: "电视剧", Title: &title, TMDBID: &id, Source: "自定义下载器", SeasonEpisode: &se, Resolve: true}}
}

func TestHistoryAndUnknownLifecycle(t *testing.T) {
	f := newFixture(t)
	q := example()
	for i := 0; i < 2; i++ {
		if f.call(t, "record-unknown", q) != true {
			t.Fatal("pending entry lost its alert")
		}
	}
	f.count(t, "TRANSFER_UNKNOWN", 1)
	f.call(t, "record", q)
	f.count(t, "TRANSFER_UNKNOWN WHERE STATE='Y'", 1)
	f.count(t, "TRANSFER_BLACKLIST WHERE PATH='/stage/film.mkv'", 1)
	if f.call(t, "record-unknown", q) != false {
		t.Fatal("already handled entry reported again")
	}
	f.exec(t, `UPDATE TRANSFER_HISTORY SET DATE='old';
		INSERT INTO TRANSFER_HISTORY (ID,MODE,TMDBID,TITLE,SOURCE_PATH,SOURCE_FILENAME,DEST_PATH,DEST_FILENAME,DATE) VALUES(7,'移动',19,'different','/stage','film.mkv','/library','film.mkv','older')`)
	f.call(t, "record", q)
	f.count(t, "TRANSFER_HISTORY WHERE DATE NOT IN ('old','older')", 2)
	p := f.call(t, "history-page", request{Search: "f_lm", Limit: 1, Offset: 1}).(map[string]any)
	rows := p["Rows"].([]any)
	if p["Total"] != float64(2) || len(rows) != 1 {
		t.Fatal(p)
	}
	counts := f.call(t, "statistics", request{Days: 30}).([]any)
	if len(counts) != 2 {
		t.Fatal(counts)
	}
	row := rows[0].(map[string]any)
	if row["TITLE"] != "影片" || row["YEAR"] != nil || row["CATEGORY"] != nil || row["DEST"] != "/library/" || row["TMDBID"] != float64(19) {
		t.Fatal(row)
	}
	if f.call(t, "history-id", request{ID: 7}).([]any)[0].(map[string]any)["MODE"] != "移动" {
		t.Fatal("duplicate metadata was replaced")
	}
	if got := f.call(t, "media", request{RecordInput: RecordInput{TMDBID: q.TMDBID}, Season: "S01"}).([]any); len(got) != 1 {
		t.Fatal(got)
	}
	if got := f.call(t, "media", q).([]any); len(got) != 1 {
		t.Fatal(got)
	}
	for _, id := range []int64{1, 7} {
		f.call(t, "delete-history", request{ID: id})
	}
	q.Mode = "硬链接"
	q.Dest = "/new"
	if f.call(t, "record-unknown", q) != true {
		t.Fatal("handled entry without history should reopen")
	}
	f.count(t, "TRANSFER_UNKNOWN WHERE STATE='N' AND MODE='硬链接' AND DEST='/new'", 1)
	f.exec(t, "INSERT INTO TRANSFER_UNKNOWN(ID,PATH,STATE) VALUES(9,'/untouched','Y')")
	p = f.call(t, "unknown-page", request{Search: "film", Limit: 10}).(map[string]any)
	if p["Total"] != float64(1) || len(f.call(t, "pending", request{}).([]any)) != 1 {
		t.Fatal(p)
	}
	f.call(t, "clear-pending", request{})
	if f.call(t, "unknown-count", request{}) != float64(1) || f.call(t, "unknown-id", request{ID: 9}).([]any)[0].(map[string]any)["STATE"] != "Y" {
		t.Fatal("clearing pending affected handled row")
	}
	f.call(t, "delete-unknown", request{ID: 9})
	f.count(t, "TRANSFER_UNKNOWN", 0)
}

func TestConcurrentWritersAndRollback(t *testing.T) {
	f := newFixture(t)
	q := example()
	raw, _ := json.Marshal(q)
	run := func(op string) error {
		return Command(context.Background(), f.path, op, bytes.NewReader(raw), io.Discard)
	}
	for _, op := range []string{"record-unknown", "record"} {
		var g sync.WaitGroup
		for i := 0; i < 8; i++ {
			g.Add(1)
			go func() {
				defer g.Done()
				if err := run(op); err != nil {
					t.Error(err)
				}
			}()
		}
		g.Wait()
	}
	f.count(t, "TRANSFER_HISTORY", 1)
	f.count(t, "TRANSFER_BLACKLIST", 1)
	f.count(t, "TRANSFER_UNKNOWN WHERE STATE='Y'", 1)
	f.exec(t, `DELETE FROM TRANSFER_BLACKLIST; UPDATE TRANSFER_HISTORY SET DATE='original';UPDATE TRANSFER_UNKNOWN SET STATE='N';
	CREATE TRIGGER skipmarker BEFORE INSERT ON TRANSFER_BLACKLIST BEGIN SELECT RAISE(IGNORE); END`)
	if run("record") == nil {
		t.Fatal("ignored marker was reported as success")
	}
	f.count(t, "TRANSFER_HISTORY WHERE DATE='original'", 1)
	f.count(t, "TRANSFER_UNKNOWN WHERE STATE='N'", 1)
	f.exec(t, `DELETE FROM TRANSFER_HISTORY;UPDATE TRANSFER_UNKNOWN SET STATE='Y';
	CREATE TRIGGER skipqueue BEFORE INSERT ON TRANSFER_UNKNOWN BEGIN SELECT RAISE(IGNORE); END`)
	if run("record-unknown") == nil {
		t.Fatal("lost reopened entry")
	}
	f.count(t, "TRANSFER_UNKNOWN WHERE STATE='Y'", 1)
	f.exec(t, `DROP TRIGGER skipmarker;UPDATE TRANSFER_UNKNOWN SET STATE='N';
	CREATE TABLE GO_ORGANIZATION_UNKNOWN_LINKS(RECORD_ID INTEGER,STATE TEXT);
	INSERT INTO GO_ORGANIZATION_UNKNOWN_LINKS VALUES(1,'pending')`)
	for _, op := range []string{"record", "resolve", "clear-pending"} {
		if run(op) == nil {
			t.Fatal("mutated assigned unknown", op)
		}
	}
	f.count(t, "TRANSFER_HISTORY", 0)
	f.count(t, "TRANSFER_UNKNOWN WHERE STATE='N'", 1)
	f.count(t, "TRANSFER_BLACKLIST", 0)
}

func TestRelativePathsAndMissingTargets(t *testing.T) {
	f := newFixture(t)
	q := example()
	q.Path = "folder/../film.mkv"
	q.Target = ""
	q.Resolve = false
	f.call(t, "record", q)
	f.call(t, "record", q)
	f.count(t, "TRANSFER_HISTORY WHERE SOURCE_PATH='' AND SOURCE_FILENAME='film.mkv' AND DEST_PATH='' AND DEST_FILENAME=''", 2)
	if filepath.Separator == '/' {
		dir, name := splitPath(cleanPath("//share//film"))
		if dir != "//share" || name != "film" {
			t.Fatal(dir, name)
		}
	}
}
