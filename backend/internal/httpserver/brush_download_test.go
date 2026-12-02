package httpserver

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/database"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/downloadhistory"
	"github.com/0xforee/nas-tools/backend/internal/torrentmeta"
)

func TestBrushSelectionBoundariesAndEvidence(t *testing.T) {
	now := time.Now()
	hour := now.Add(-time.Hour)
	yes, no, zero := true, false, int64(0)
	for _, tc := range []struct{ key, rule, want string }{
		{"include", `(?<=S)01`, "match"}, {"include", "s01", "skip"}, {"exclude", "S01", "skip"}, {"include", "[", "skip"},
		{"size", "gt#1", "match"}, {"size", "lt#1", "match"}, {"size", "bw#1,2", "skip"}, {"size", "gt#NaN", "skip"},
		{"peercount", "1", "match"}, {"peercount", "lt#0", "skip"}, {"peercount", "bw#0,0", "match"},
		{"pubdate", "gt#1", "skip"}, {"pubdate", "lt#1", "skip"}, {"pubdate", "bw#1,2", "match"},
		{"free", "2XFREE", "skip"}, {"free", "FREE", "match"}, {"hr", "HR", "match"}, {"peercount", "#", "match"},
	} {
		s := brushSelection{map[string]any{tc.key: tc.rule}, "Film.S01", 1 << 30, &hour}
		got := s.match(brushAttributes{Free: &yes, HitAndRun: &no, Seeders: &zero}, now, func() bool { return true })
		if got != tc.want {
			t.Errorf("%v: %s", tc, got)
		}
	}
	for key, value := range map[string]string{"pubdate": "lt#1", "free": "FREE", "hr": "HR", "peercount": "1"} {
		s := brushSelection{Rules: map[string]any{key: value}}
		if got := s.match(brushAttributes{}, now, func() bool { return true }); got != "retry" {
			t.Fatal(key, got)
		}
	}
	s := brushSelection{Rules: map[string]any{"include": "Film"}, Title: "Film"}
	if got := s.match(brushAttributes{}, now, func() bool { return false }); got != "retry" {
		t.Fatal(got)
	}
}

func TestBrushDownloadRecoveryAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	if err := database.PrepareApplicationDatabases(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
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
	exec(`INSERT INTO CONFIG_SITE(ID,INCLUDE,RSSURL) VALUES(2,'S','feed');
	INSERT INTO SITE_BRUSH_TASK(ID,SITE,STATE,DOWNLOADER,RSS_RULE,BRUSHTASK_FREE_DDL_DELETE,DOWNLOAD_COUNT) VALUES(7,'2','Y','8','rules','Y',5);`)
	call := func(op string, q brushDownloadRequest) (string, error) {
		b, _ := json.Marshal(q)
		var out bytes.Buffer
		err := BrushDownloadCommand(t.Context(), path, op, bytes.NewReader(b), &out)
		return out.String(), err
	}
	q := brushDownloadRequest{TaskID: 7, SiteID: 2, FeedURL: "feed", Title: "Film", Enclosure: "link", Downloader: "8", RuleSource: "rules", Size: 140, Deadline: "20300101_0010"}
	reserve := func(q brushDownloadRequest) string {
		t.Helper()
		out, err := call("reserve", q)
		if err != nil {
			t.Fatal(err)
		}
		var token string
		if err := json.Unmarshal([]byte(out), &token); err != nil {
			t.Fatal(err)
		}
		return token
	}
	stale := q
	stale.RuleSource = "old"
	if reserve(stale) != "" {
		t.Fatal("reserved a stale rule")
	}
	var wg sync.WaitGroup
	results := make(chan string, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := call("reserve", q)
			if err != nil {
				t.Error(err)
				return
			}
			var token string
			if json.Unmarshal([]byte(out), &token) != nil {
				t.Error(out)
			}
			if token != "" {
				results <- token
			}
		}()
	}
	wg.Wait()
	close(results)
	if len(results) != 1 {
		t.Fatalf("reservation winners: %d", len(results))
	}
	token := <-results
	exec(`INSERT INTO SITE_BRUSH_TASK(ID,SITE,STATE,DOWNLOADER,RSS_RULE) VALUES(8,'2','Y','8','rules')`)
	competing := q
	competing.TaskID = 8
	if reserve(competing) != "" {
		t.Fatal("two brush tasks reserved one enclosure")
	}
	assertCounts := func(history, count int) {
		t.Helper()
		var h, c int
		if err := db.QueryRow("SELECT (SELECT COUNT(*) FROM SITE_BRUSH_TORRENTS), DOWNLOAD_COUNT FROM SITE_BRUSH_TASK WHERE ID=7").Scan(&h, &c); err != nil || h != history || c != count {
			t.Fatal(h, c, err)
		}
	}
	r := brushDownloadRequest{Token: token, RemoteID: "remote1"}
	exec(`CREATE TRIGGER fixture_count_failure BEFORE UPDATE OF DOWNLOAD_COUNT ON SITE_BRUSH_TASK BEGIN SELECT RAISE(ABORT,'unavailable'); END;`)
	if _, err := call("accept", r); err != nil {
		t.Fatal(err)
	}
	if _, err := call("finish", r); err == nil {
		t.Fatal("expected accounting failure")
	}
	assertCounts(0, 5)
	if reserve(q) != "" {
		t.Fatal("resubmitted before recovery")
	}
	exec("DROP TRIGGER fixture_count_failure; UPDATE SITE_BRUSH_TASK SET STATE='S' WHERE ID=7")
	if out, err := call("recover", brushDownloadRequest{}); err != nil || out != "1\n" {
		t.Fatal(out, err)
	}
	assertCounts(1, 6)
	if out, err := call("recover", brushDownloadRequest{}); err != nil || out != "0\n" {
		t.Fatal(out, err)
	}
	var deadline string
	if err := db.QueryRow("SELECT FREE_DEADLINE FROM SITE_BRUSH_TORRENTS").Scan(&deadline); err != nil || deadline != q.Deadline {
		t.Fatal(deadline, err)
	}
	exec("UPDATE SITE_BRUSH_TASK SET STATE='Y'")
	if reserve(q) != "" {
		t.Fatal("repeated old enclosure")
	}
	q.Enclosure = "another-link"
	if _, err := call("accept", brushDownloadRequest{Token: reserve(q), RemoteID: "remote1"}); err == nil {
		t.Fatal("double counted same downloader ID")
	}
	q.Enclosure = "partial"
	q.Partial = true
	r = brushDownloadRequest{Token: reserve(q), RemoteID: "remote2"}
	if _, err := call("accept", r); err != nil {
		t.Fatal(err)
	}
	if _, err := call("recover", brushDownloadRequest{}); err != nil {
		t.Fatal(err)
	}
	assertCounts(1, 6)
	r.Size = 50
	if _, err := call("selected", r); err != nil {
		t.Fatal(err)
	}
	if _, err := call("finish", r); err != nil {
		t.Fatal(err)
	}
	assertCounts(2, 7)
	var size string
	if err := db.QueryRow("SELECT TORRENT_SIZE FROM SITE_BRUSH_TORRENTS WHERE DOWNLOAD_ID='remote2'").Scan(&size); err != nil || size != "50" {
		t.Fatal(size, err)
	}
	q.Enclosure = "orphan"
	r.Token = reserve(q)
	r.RemoteID = "remote3"
	exec("DELETE FROM SITE_BRUSH_TASK; INSERT INTO SITE_BRUSH_TASK(ID,DOWNLOAD_COUNT) VALUES(7,0)")
	if _, err := call("accept", r); err == nil {
		t.Fatal("attached receipt to reused task ID")
	}
	assertCounts(2, 0)
}

func TestBrushAddedNoticeUsesConfirmedSelectionAndTaskSwitch(t *testing.T) {
	dir := t.TempDir()
	if err := database.PrepareApplicationDatabases(dir); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(brushReceiptSchema)
	exec(`INSERT INTO CONFIG_SITE(ID,INCLUDE,RSSURL) VALUES(2,'S','feed');
	INSERT INTO SITE_BRUSH_TASK(ID,NAME,SITE,STATE,DOWNLOADER,SENDMESSAGE) VALUES(7,'fixture','2','Y','8','Y');
	INSERT INTO DOWNLOADER(ID,NAME) VALUES(8,'mock client');
	INSERT INTO MESSAGE_CLIENT(ID,NAME,TYPE,CONFIG,SWITCHS,ENABLED) VALUES
	(1,'add','webhook','{}','["brushtask_added"]',1),(2,'remove','webhook','{}','["brushtask_remove"]',1)`)
	q := brushDownloadRequest{TaskID: 7, SiteID: 2, FeedURL: "feed", Title: "Fixture", Downloader: "8", Size: 8192, Partial: true, noticeLink: "http://local.invalid?next=brushtask"}
	for _, mode := range []string{"normal", "disable-before-confirm", "enable-after-reserve", "old-receipt", "existing-history"} {
		q.Enclosure = mode
		send := "Y"
		if mode == "enable-after-reserve" {
			send = "N"
		}
		exec("UPDATE SITE_BRUSH_TASK SET SENDMESSAGE=? WHERE ID=7", send)
		token, err := reserveBrushDownload(ctx, db, q, nil)
		if err != nil || token == "" {
			t.Fatal(mode, err)
		}
		if err = acceptBrushDownload(ctx, db, token, "remote-"+mode); err != nil {
			t.Fatal(err)
		}
		if done, err := finishBrushDownload(ctx, db, token); err != nil || done {
			t.Fatal("unconfirmed selection", done, err)
		}
		exec("UPDATE GO_BRUSH_SUBMISSION SET size=1024,ready=1 WHERE token=?", token)
		switch mode {
		case "normal":
			exec("UPDATE DOWNLOADER SET NAME='changed' WHERE ID=8")
			exec("CREATE TRIGGER reject_notice BEFORE DELETE ON GO_BRUSH_SUBMISSION BEGIN SELECT RAISE(ABORT,'fixture'); END")
			if _, err = finishBrushDownload(ctx, db, token); err == nil {
				t.Fatal("expected rollback")
			}
			var n int
			if err = db.QueryRow("SELECT COUNT(*) FROM SITE_BRUSH_TORRENTS").Scan(&n); err != nil || n != 0 {
				t.Fatal(n, err)
			}
			exec("DROP TRIGGER reject_notice")
		case "disable-before-confirm":
			exec("UPDATE SITE_BRUSH_TASK SET SENDMESSAGE='N'")
		case "enable-after-reserve":
			exec("UPDATE SITE_BRUSH_TASK SET SENDMESSAGE='Y'")
		case "old-receipt":
			exec("DELETE FROM GO_BRUSH_ADD_NOTICE WHERE token=?", token)
		case "existing-history":
			exec("INSERT INTO SITE_BRUSH_TORRENTS(TASK_ID,DOWNLOADER,ENCLOSURE,DOWNLOAD_ID) VALUES(7,8,?,?)", mode, "remote-"+mode)
		}
		if n, err := recoverBrushDownloads(ctx, db, 7); err != nil || n != 1 {
			t.Fatal(mode, n, err)
		}
		if done, err := finishBrushDownload(ctx, db, token); err != nil || done {
			t.Fatal(mode, done, err)
		}
	}
	var messages, deliveries, intents int
	var body, data string
	err = db.QueryRow(`SELECT (SELECT COUNT(*) FROM GO_MESSAGE_CENTER), (SELECT COUNT(*) FROM GO_NOTIFICATION_DELIVERIES),
	(SELECT COUNT(*) FROM GO_BRUSH_ADD_NOTICE),e.BODY,x.DATA FROM GO_BUSINESS_EVENTS e JOIN GO_BUSINESS_EVENT_DATA x ON x.EVENT_ID=e.ID
	JOIN GO_NOTIFICATION_DELIVERIES d ON d.EVENT_ID=e.ID WHERE e.KIND='brushtask_added' AND d.CHANNEL_ID=1`).Scan(&messages, &deliveries, &intents, &body, &data)
	if err != nil || messages != 1 || deliveries != 1 || intents != 0 || !strings.Contains(body, "下载器名：mock client\n种子名称：Fixture\n种子大小：1.0K\n添加时间：") || !strings.Contains(data, q.noticeLink) {
		t.Fatal(err, messages, deliveries, intents, body, data)
	}
}

func TestBrushPartialMediaSurvivesFailedCommitAndStoppedTask(t *testing.T) {
	ctx := t.Context()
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
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	count := func(query string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, query).Scan(&n); err != nil || n != want {
			t.Fatalf("%s: got %d, want %d (%v)", query, n, want, err)
		}
	}
	exec(brushReceiptSchema + brushFractionSchema)
	exec(`INSERT INTO CONFIG_SITE(ID,INCLUDE,RSSURL) VALUES(2,'S','feed');
	INSERT INTO SITE_BRUSH_TASK(ID,NAME,SITE,STATE,DOWNLOADER,SENDMESSAGE,DOWNLOAD_COUNT) VALUES(7,'fixture','2','Y','8','Y',0);
	INSERT INTO DOWNLOADER(ID,NAME) VALUES(8,'fixture');`)
	title, enclosure, mediaID, savePath := "Film", "fixture-enclosure", "42", "/mapped/film"
	q := brushSubmitRequest{Brush: brushDownloadRequest{TaskID: 7, SiteID: 2, FeedURL: "feed", Title: title, Enclosure: enclosure,
		Downloader: "8", Partial: true, Size: 8192}, SavePath: &savePath, Media: downloadhistory.Media{
		"TITLE": &title, "YEAR": nil, "TYPE": nil, "TMDBID": &mediaID, "SE": nil, "VOTE": nil, "POSTER": nil,
		"OVERVIEW": nil, "TORRENT": nil, "ENCLOSURE": &title, "SITE": nil, "DESC": nil,
	}}
	if _, err = q.inputReceipt(downloaderconfig.Downloader{}, torrentmeta.TransferMetadata{}); err != downloadhistory.ErrInput {
		t.Fatalf("wrong enclosure: %v", err)
	}
	q.Media["ENCLOSURE"] = &enclosure
	input, err := q.inputReceipt(downloaderconfig.Downloader{}, torrentmeta.TransferMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	token, err := reserveBrushDownload(ctx, db, q.Brush, input)
	if err != nil || token == "" {
		t.Fatalf("reserve: %v", err)
	}
	const remote = "remote-fixture"
	if err = acceptBrushDownload(ctx, db, token, remote); err != nil {
		t.Fatal(err)
	}
	oldCall, err := json.Marshal(brushDownloadRequest{Token: token, RemoteID: remote, Size: 8192})
	if err != nil {
		t.Fatal(err)
	}
	if err = BrushDownloadCommand(ctx, filepath.Join(dir, "config.yaml"), "selected", bytes.NewReader(oldCall), new(bytes.Buffer)); err == nil {
		t.Fatal("legacy caller confirmed a native partial download without selection evidence")
	}
	if err = recoverScheduledBrushReceipts(ctx, path); err != nil {
		t.Fatal(err)
	}
	count("SELECT COUNT(*) FROM SITE_BRUSH_TORRENTS", 0)
	exec("INSERT INTO GO_BRUSH_FRACTION(token,config_digest,proof,size) VALUES(?,'config','verified',1024)", token)
	if err = markBrushFractionReady(ctx, db, token, remote, "verified"); err != nil {
		t.Fatal(err)
	}
	exec("CREATE TRIGGER reject_media BEFORE INSERT ON DOWNLOAD_HISTORY BEGIN SELECT RAISE(ABORT,'fixture'); END")
	result := brushSubmitResult{Token: token, Task: remote}
	if !completeBrushSubmission(ctx, db, q.Brush, result, nil).Pending {
		t.Fatal("failed media write acknowledged")
	}
	count("SELECT COUNT(*) FROM SITE_BRUSH_TORRENTS", 0)
	count("SELECT DOWNLOAD_COUNT FROM SITE_BRUSH_TASK", 0)
	count("SELECT COUNT(*) FROM GO_BRUSH_PARTIAL_INPUT", 1)
	exec("DROP TRIGGER reject_media; UPDATE SITE_BRUSH_TASK SET STATE='S'")
	for range 2 {
		if err = recoverScheduledBrushReceipts(ctx, path); err != nil {
			t.Fatal(err)
		}
	}
	count("SELECT COUNT(*) FROM DOWNLOAD_HISTORY WHERE DOWNLOAD_ID='remote-fixture' AND SAVE_PATH='/mapped/film' AND TITLE='Film' AND TMDBID='42' AND YEAR IS NULL", 1)
	count("SELECT COUNT(*) FROM SITE_BRUSH_TORRENTS WHERE TORRENT_SIZE=1024", 1)
	count("SELECT DOWNLOAD_COUNT FROM SITE_BRUSH_TASK", 1)
	count("SELECT COUNT(*) FROM GO_MESSAGE_CENTER", 1)
	count("SELECT COUNT(*) FROM GO_BRUSH_PARTIAL_INPUT", 0)
	if completeBrushSubmission(ctx, db, q.Brush, result, nil).Pending {
		t.Fatal("same receipt was already recovered")
	}
}
