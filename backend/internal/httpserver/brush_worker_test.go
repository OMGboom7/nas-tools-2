package httpserver

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/brush"
	"github.com/0xforee/nas-tools/backend/internal/database"
)

type brushFixture struct {
	tasks            map[string]brush.Task
	limited, removed []string
}

func (f *brushFixture) BrushTasks(_ context.Context, ids []string) (out []brush.Task, err error) {
	for _, id := range ids {
		if t, ok := f.tasks[id]; ok {
			out = append(out, t)
		}
	}
	return
}
func (f *brushFixture) LimitBrushTask(_ context.Context, id string) error {
	t := f.tasks[id]
	t.Limited = true
	f.tasks[id] = t
	f.limited = append(f.limited, id)
	return nil
}
func (f *brushFixture) RemoveBrushTasks(_ context.Context, ids []string) error {
	for _, id := range ids {
		f.removed = append(f.removed, id)
		delete(f.tasks, id)
	}
	return errors.New("lost response")
}
func TestBrushWorkerLostRemoteResponse(t *testing.T) {
	dir := t.TempDir()
	if err := database.PrepareApplicationDatabases(dir); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO DOWNLOADER(ID,TYPE,CONFIG,ENABLED) VALUES(1,'qbittorrent','{}',1);
INSERT INTO SITE_BRUSH_TASK(ID,DOWNLOADER,STATE,REMOVE_RULE,BRUSHTASK_FREE_LIMIT_SPEED,SENDMESSAGE) VALUES(2,'1','S','{"ratio":"gt#1"}','Y','Y');
INSERT INTO SITE_BRUSH_TORRENTS(TASK_ID,DOWNLOADER,DOWNLOAD_ID,FREE_DEADLINE) VALUES('2','1','expired','20200101_0000'),('2','1','done',''),('2','1','paused','');`)
	if err != nil {
		t.Fatal(err)
	}
	f := &brushFixture{tasks: map[string]brush.Task{"expired": {ID: "expired", Active: true, Size: 100}, "done": {ID: "done", Active: true, Completed: true, Ratio: 2, Uploaded: 200, Downloaded: 100}, "paused": {ID: "paused"}}}
	run := func() error {
		q := brushAccountingRequest{nativeNotices: true, brushMaintenanceRequest: brushMaintenanceRequest{TaskID: 2, Downloader: "1"}}
		res, err := accountBrushScan(t.Context(), db, "begin", q)
		if err != nil {
			return err
		}
		_, err = executeBrushMaintenance(t.Context(), db, q, res.(brushScanStart), f, "test")
		return err
	}
	if run() == nil {
		t.Fatal("lost remote response")
	}
	// The notification is part of the recovered removal, even when its
	// original caller no longer has the torrent name and reason in memory.
	if _, err = db.Exec("CREATE TRIGGER reject_notice BEFORE INSERT ON GO_MESSAGE_CENTER BEGIN SELECT RAISE(ABORT,'interrupted'); END"); err != nil {
		t.Fatal(err)
	}
	if err = run(); err == nil {
		t.Fatal("expected notification transaction to roll back")
	}
	var active, intent int
	if err = db.QueryRow(`SELECT (SELECT COUNT(*) FROM SITE_BRUSH_TORRENTS WHERE DOWNLOAD_ID='done'),(SELECT COUNT(*) FROM GO_BRUSH_NOTICE_INTENT WHERE action='remove')`).Scan(&active, &intent); err != nil || active != 1 || intent != 1 {
		t.Fatal(err, active, intent)
	}
	if _, err = db.Exec("DROP TRIGGER reject_notice"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = run(); err != nil {
			t.Fatal(err)
		}
	}
	var u, d, n, paused int
	err = db.QueryRow("SELECT UPLOAD_SIZE,DOWNLOAD_SIZE,REMOVE_COUNT,(SELECT COUNT(*) FROM SITE_BRUSH_TORRENTS WHERE DOWNLOAD_ID='paused') FROM SITE_BRUSH_TASK").Scan(&u, &d, &n, &paused)
	if err != nil || u != 200 || d != 100 || n != 1 || paused != 1 || len(f.removed) != 1 || len(f.limited) != 1 {
		t.Fatal(err, u, d, n, paused, f.removed, f.limited)
	}
	var events, center, intents int
	err = db.QueryRow(`SELECT (SELECT COUNT(*) FROM GO_BUSINESS_EVENTS WHERE KIND='brushtask_remove'),(SELECT COUNT(*) FROM GO_MESSAGE_CENTER),(SELECT COUNT(*) FROM GO_BRUSH_NOTICE_INTENT)`).Scan(&events, &center, &intents)
	if err != nil || events != 2 || center != 2 || intents != 0 {
		t.Fatal(err, events, center, intents)
	}
}

func TestBrushScheduleRequiresRunningRSSAndClaimsOneCycle(t *testing.T) {
	dir := t.TempDir()
	if err := database.PrepareApplicationDatabases(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "user.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO DOWNLOADER(ID,TYPE,CONFIG,ENABLED) VALUES(1,'qbittorrent','{}',1);
	INSERT INTO SITE_BRUSH_TASK(ID,DOWNLOADER,STATE,INTEVAL) VALUES(1,'1','Y','bad'),(2,'1','S','5'),(3,'1','N','1')`)
	check := func(count int) {
		t.Helper()
		rows, err := brushScheduledTasks(t.Context(), db)
		if err != nil || len(rows) != count {
			t.Fatal(rows, err)
		}
	}
	check(0)
	exec("UPDATE SITE_BRUSH_TASK SET INTEVAL='15 1 * * mon' WHERE ID=1")
	check(2)
	tick := func() {
		t.Helper()
		if err := brushScheduleTick(t.Context(), filepath.Join(dir, "config.yaml"), path); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	exec("CREATE TRIGGER no_second_scan BEFORE INSERT ON GO_BRUSH_SCAN BEGIN SELECT RAISE(ABORT,'unexpected duplicate scan'); END")
	tick()
	exec("UPDATE SITE_BRUSH_TASK SET STATE='S' WHERE ID=1")
	check(0)
}
