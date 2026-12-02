package httpserver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/database"
	"github.com/0xforee/nas-tools/backend/internal/transferhistory"
)

func TestClassicTransferNoticeRendering(t *testing.T) {
	m := classicTransferMedia{Title: "示例 (2026)", Type: "电影", Vote: "评分：8.1", Category: "动画", Quality: "WEB-DL", Team: "字幕组", Custom: "内嵌", Source: "目录同步", Existing: 1, Categorized: true, Size: 1024}
	for _, test := range []struct {
		simple      bool
		kind        string
		total       int
		title, body string
	}{
		{false, "电影", 0, "示例 (2026) 已入库", "评分：8.1，类型：电影，类别：动画，质量：WEB-DL，发布组/字幕组：字幕组，大小：1.0K，来自：目录同步，1个文件已存在"},
		{true, "电影", 0, "示例 (2026) 已入库", "内嵌.字幕组，1.0K，WEB-DL，类型：动画，1个文件已存在"},
		{false, "电视剧", 1, "示例 (2026) S01E01 已入库", "评分：8.1，类型：电视剧，类别：动画，质量：WEB-DL，发布组/字幕组：字幕组，大小：1.0K，来自：目录同步"},
		{false, "动漫", 3, "示例 (2026) S01 共3集 已入库", "评分：8.1，类型：动漫，类别：动画，质量：WEB-DL，发布组/字幕组：字幕组，总大小：1.0K，来自：目录同步"},
		{true, "动漫", 3, "示例 (2026) S01 共3集 已入库", "内嵌.字幕组，1.0K，WEB-DL，类型：动漫，动画"},
	} {
		m.Type, m.Simple, m.Total, m.Season, m.SeasonEpisode = test.kind, test.simple, test.total, "S01", "S01E01"
		title, body := m.render()
		if title != test.title || body != test.body {
			t.Fatal(title, body)
		}
	}
}

func TestClassicTransferNotificationsAtomicScopedAndIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("app:\n  domain: https://nas.invalid/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := database.PrepareApplicationDatabases(dir); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var mu sync.Mutex
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		mu.Unlock()
		w.WriteHeader(200)
	}))
	defer server.Close()
	conf, _ := json.Marshal(map[string]string{"url": server.URL, "method": "POST"})
	for _, c := range []struct {
		id, on int
		sw     string
	}{{1, 1, `["transfer_finished"]`}, {2, 1, `["transfer_fail"]`}, {3, 0, `["transfer_finished"]`}, {4, 1, `["download_start"]`}} {
		if _, err := db.Exec("INSERT INTO MESSAGE_CLIENT(ID,NAME,TYPE,CONFIG,SWITCHS,ENABLED) VALUES(?,'fixture','webhook',?,?,?)", c.id, string(conf), c.sw, c.on); err != nil {
			t.Fatal(err)
		}
	}
	run := strings.Repeat("a", 32)
	id := int64(11)
	h := transferhistory.RecordInput{Path: "/source/a.mkv", Target: "/library/a.mkv", Mode: "复制", Source: "目录同步", Type: "电影", TMDBID: &id}
	m := classicTransferMedia{Title: "电影样本", Type: "电影", Source: h.Source, Art: transferNoticeAttachment{Kind: "movie", Thumb: "https://nas.invalid/thumb"}, Size: 2048}
	q := classicTransferRequest{Run: run, Item: 1, History: &h, Media: &m}
	call := func(op string, p classicTransferRequest) error {
		raw, _ := json.Marshal(p)
		var out bytes.Buffer
		return ClassicTransferCommand(context.Background(), path, op, bytes.NewReader(raw), &out)
	}
	ok := func(op string, p classicTransferRequest) {
		t.Helper()
		if err := call(op, p); err != nil {
			t.Fatal(op, err)
		}
	}
	count := func(table string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != want {
			t.Fatal(table, n, want, err)
		}
	}
	ok("item", q)
	ok("item", q)
	count("TRANSFER_HISTORY", 1)
	count("GO_MESSAGE_CENTER", 1)
	count("GO_NOTIFICATION_DELIVERIES WHERE STATE='sent' AND CHANNEL_ID=1", 1)
	m.Title = "冲突"
	if err := call("item", q); err == nil {
		t.Fatal("replayed a different item")
	}
	first := 1
	m.Title, m.Type, m.Season, m.SeasonEpisode, m.Total, m.First = "剧集样本", "动漫", "S01", "S01E01", 1, &first
	h.Type = m.Type
	q.Item = 2
	h.Path = "/source/b.mkv"
	ok("item", q)
	q.Item = 3
	h.Path = "/source/other-edition.mkv"
	ok("item", q)
	q.Item = 4
	first = 2
	h.Path = "/source/c.mkv"
	ok("item", q)
	count("GO_MESSAGE_CENTER", 1)
	ok("summary", classicTransferRequest{Run: run})
	ok("summary", classicTransferRequest{Run: run})
	count("GO_MESSAGE_CENTER WHERE TITLE='剧集样本 S01 共2集 已入库' AND CONTENT LIKE '%总大小：4.0K%'", 1)
	fail := classicTransferRequest{Run: run, Count: 2, Path: "/source", Reason: "测试失败"}
	ok("failure", fail)
	ok("failure", fail)
	count("GO_MESSAGE_CENTER", 3)
	count("GO_NOTIFICATION_DELIVERIES WHERE STATE='sent' AND CHANNEL_ID=2", 1)
	q.Item = 5
	if err := call("item", q); err == nil {
		t.Fatal("closed run accepted more files")
	}
	mu.Lock()
	got := strings.Join(bodies, "\n")
	n := len(bodies)
	mu.Unlock()
	if n != 3 || !strings.Contains(got, "next=history") || !strings.Contains(got, "next=unidentification") || !strings.Contains(got, "nas.invalid/thumb") {
		t.Fatal(n, got)
	}
	// Interrupt before a delivery is claimed. A freshly constructed mixed-mode
	// worker may deliver this receipt, but cannot pick up a different producer.
	if _, err := db.Exec("CREATE TRIGGER pause_claim BEFORE UPDATE ON GO_NOTIFICATION_DELIVERIES WHEN NEW.STATE='sending' BEGIN SELECT RAISE(ABORT,'pause'); END"); err != nil {
		t.Fatal(err)
	}
	fail.Run = strings.Repeat("c", 32)
	ok("failure", fail)
	count("GO_NOTIFICATION_DELIVERIES WHERE STATE='pending'", 1)
	if _, err := db.Exec(`DROP TRIGGER pause_claim;
	INSERT INTO GO_BUSINESS_EVENTS VALUES('unrelated','plugin_message','other','other','other','2000');
	INSERT INTO GO_NOTIFICATION_DELIVERIES SELECT 'unrelated','unrelated',CHANNEL_ID,CHANNEL_NAME,CHANNEL_TYPE,CONFIG_DIGEST,'pending','','',UPDATED FROM GO_NOTIFICATION_DELIVERIES WHERE STATE='pending'`); err != nil {
		t.Fatal(err)
	}
	mixed := businessNotifications{classicConfigPath: path, organizer: &organizationAPI{service: subscriptionService{databasePath: filepath.Join(dir, "user.db")}}}
	for i := 0; i < 2; i++ {
		if err := mixed.tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	count("GO_NOTIFICATION_DELIVERIES WHERE STATE='pending' AND ID='unrelated'", 1)
	count("GO_NOTIFICATION_DELIVERIES WHERE STATE='sent'", 4)
	q.Run = strings.Repeat("d", 32)
	q.Item = 1
	ok("item", q)
	ok("abandon", classicTransferRequest{Run: q.Run})
	if err := call("summary", classicTransferRequest{Run: q.Run}); err == nil {
		t.Fatal("abandoned series emitted")
	}
	count("GO_CLASSIC_TRANSFER_NOTICES WHERE MEDIA IS NOT NULL", 0)
	if _, err := db.Exec("CREATE TRIGGER skip_notice BEFORE INSERT ON GO_MESSAGE_CENTER BEGIN SELECT RAISE(IGNORE); END"); err != nil {
		t.Fatal(err)
	}
	q.Run = strings.Repeat("b", 32)
	q.Item = 1
	m.Type = "电影"
	h.Type = m.Type
	h.Path = "/failed.mkv"
	if err := call("item", q); err == nil {
		t.Fatal("failed notice acknowledged")
	}
	count("TRANSFER_HISTORY", 4)
	count("TRANSFER_BLACKLIST", 4)
	count("GO_CLASSIC_TRANSFER_NOTICES WHERE RUN='"+q.Run+"'", 0)
}
