package httpserver

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/database"
)

func TestBrushScanUsesTaskFeedAndBindsEachSubmission(t *testing.T) {
	dir := t.TempDir()
	if err := database.PrepareApplicationDatabases(dir); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, []byte("app: {user_agent: fixture-scan}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	var hits atomic.Int32
	var body atomic.Value
	body.Store(`<rss><channel><item><title>Other</title><link>skip</link></item>
	<item><title>Film undated</title><link>unknown</link></item>
	<item><title>Film one</title><enclosure url="selected" length="4096"/><pubDate>2025-11-01T12:00:00+08:00</pubDate></item>
	<item><title>Duplicate</title><link>selected</link></item>
	<item><title>Film two</title><link>second</link><pubDate>Sat, 01 Nov 2025 04:00:00 GMT</pubDate></item>
	</channel></rss>`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/override" || r.UserAgent() != "fixture-scan" || r.Header.Get("Cookie") != "" {
			t.Error("incorrect site feed request")
		}
		fmt.Fprint(w, body.Load().(string))
	}))
	defer srv.Close()
	exec("INSERT INTO CONFIG_SITE(ID,NAME,INCLUDE,COOKIE,RSSURL) VALUES(2,'Fixture','S','test-only',?)", srv.URL+"/default")
	exec("INSERT INTO DOWNLOADER(ID,NAME,TYPE,CONFIG,DOWNLOAD_DIR,ENABLED) VALUES(8,'fixture','aria2','{}','[]',1)")
	exec(`INSERT INTO SITE_BRUSH_TASK(ID,SITE,DOWNLOADER,STATE,RSSURL,RSS_RULE,FRACTION_RULE,SAVEPATH,LABEL)
	VALUES(4,'2','8','Y',?,?,'{"frac_after_range":"0,1"}','/mapped','first,second')`, srv.URL+"/override", `{'include':'Film','pubdate':'gt#1','upspeed':'20'}`)
	const start = "{\"taskID\":4,\"generation\":\"0123456789abcdef0123456789abcdef\"}\n"
	run := func(acks string) ([]map[string]json.RawMessage, error) {
		t.Helper()
		var output bytes.Buffer
		err := BrushScanCommand(t.Context(), cfg, "", strings.NewReader(start+acks), &output)
		var events []map[string]json.RawMessage
		for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
			if line == "" {
				continue
			}
			if strings.Contains(line, "test-only") {
				t.Fatal("leaked site cookie")
			}
			var event map[string]json.RawMessage
			if err := json.Unmarshal([]byte(line), &event); err != nil {
				t.Fatal(err)
			}
			events = append(events, event)
		}
		return events, err
	}
	events, err := run("{\"index\":1,\"accepted\":false}\n{\"index\":2,\"accepted\":true}\n")
	if err != nil || len(events) != 3 || string(events[2]["count"]) != "1" {
		t.Fatal(events, err)
	}
	var c brushScanCandidate
	if err = json.Unmarshal(events[0]["candidate"], &c); err != nil {
		t.Fatal(err)
	}
	if c.Brush.Enclosure != "selected" || c.Brush.Size != 4096 || !c.Brush.Partial || c.Rule.After != "0,1" || c.SavePath != "/mapped" || !slices.Equal(c.Tags, []string{"first", "second", "已整理"}) || c.Up != "20" || c.Brush.ScanDigest == "" {
		t.Fatal(c)
	}
	var cached int
	if err = db.QueryRow("SELECT COUNT(*) FROM GO_BRUSH_SCAN_SKIP").Scan(&cached); err != nil || cached != 1 {
		t.Fatal(cached, err)
	}
	// A stale candidate cannot reserve after the task's target directory changes.
	exec("UPDATE SITE_BRUSH_TASK SET SAVEPATH='/changed'")
	if tok, err := reserveBrushDownload(t.Context(), db, c.Brush, nil); tok != "" || err != nil {
		t.Fatal(tok, err)
	}
	exec("UPDATE SITE_BRUSH_TASK SET SAVEPATH='/mapped'")
	if tok, err := reserveBrushDownload(t.Context(), db, c.Brush, nil); tok == "" || err != nil {
		t.Fatal(tok, err)
	}
	if events, err = run("{\"index\":8,\"accepted\":true}\n"); err == nil || len(events) != 1 || !strings.Contains(string(events[0]["candidate"]), "\"second\"") {
		t.Fatal(events, err)
	}
	// Existing pending submission is excluded. Retryable articles stay eligible.
	body.Store(`<rss><channel><item><title>Film now dated</title><link>unknown</link><pubDate>2025-11-01</pubDate></item></channel></rss>`)
	if events, err = run("{\"index\":1,\"accepted\":true}\n"); err != nil || len(events) != 2 || !strings.Contains(string(events[0]["candidate"]), "\"unknown\"") {
		t.Fatal(events, err)
	}
	body.Store("RSS Link has expired, You need to get a new one!")
	if events, err = run(""); err != nil || len(events) != 1 || string(events[0]["op"]) != "\"expired\"" {
		t.Fatal(events, err)
	}
	exec("UPDATE SITE_BRUSH_TASK SET STATE='S'")
	if events, err = run(""); err != nil || len(events) != 1 || string(events[0]["count"]) != "0" || hits.Load() != 4 {
		t.Fatal(events, err, hits.Load())
	}
}

func TestBrushPublishedPreservesTimeZone(t *testing.T) {
	want := time.Date(2025, 11, 1, 4, 0, 0, 0, time.UTC)
	for _, raw := range []string{"Sat, 01 Nov 2025 12:00:00 +0800", "2025-11-01T06:00:00+02:00", "2025-11-01 04:00:00Z"} {
		if t0 := brushPublished(raw); t0 == nil || !t0.Equal(want) {
			t.Fatal(raw, t0)
		}
	}
	if brushPublished("invalid") != nil {
		t.Fatal("invented publication time")
	}
}
