package httpserver

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

const manualServicePath = "/api/v1/service/run"

func waitManualService(f *subscriptionRunFixture) {
	jobs := f.runner.mediaSync.manualJobs
	jobs.mu.Lock()
	jobs.mu.Unlock()
}

func TestManualServiceSearch(t *testing.T) {
	f := newSubscriptionRunFixture(t)
	if err := config.NewStore(f.path).Update(map[string]any{"pt.search_rss_interval": 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("UPDATE RSS_MOVIES SET STATE='R'; INSERT INTO RSS_MOVIES(ID,NAME,STATE,FUZZY_MATCH) VALUES(3,'Fuzzy','R',1)"); err != nil {
		t.Fatal(err)
	}
	res := nativeJSONRequest(f.handler, "POST", "/do", f.token, `{"cmd":"sch","data":{"item":"subscribe_search_all"}}`)
	waitManualService(f)
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"retmsg":"服务已启动"`) || f.queries != 1 || f.adds != 1 {
		t.Fatal(res.Code, res.Body.String(), f.queries, f.adds)
	}
	for _, query := range []string{"SELECT COUNT(*) FROM RSS_MOVIES WHERE ID=3", "SELECT COUNT(*) FROM RSS_TVS WHERE ID=2 AND STATE='D'", "SELECT COUNT(*) FROM RSS_HISTORY WHERE TMDBID='100'"} {
		var count int
		if err := f.db.QueryRow(query).Scan(&count); err != nil || count != 1 {
			t.Fatal(query, count, err)
		}
	}
}

func TestManualServiceRSS(t *testing.T) {
	f := newSubscriptionFeedFixture(t, false, "", func(r *http.Request) (*http.Response, error) {
		return jsonResponse(r, "<rss><channel>"+subscriptionFeedItem("Movie.2026.1080p.WEB-DL", testMagnet, "", "")+"</channel></rss>"), nil
	})
	post := func(item string, token string, status int) {
		t.Helper()
		res := performFormRequest(f.handler, manualServicePath, token, url.Values{"item": {item}})
		if res.Code != status {
			t.Fatalf("%s: %d %s", item, res.Code, res.Body.String())
		}
	}
	post("rssdownload", "", 401)
	post("pttransfer", f.token, 501)
	post("invalid", f.token, 400)
	search := f.runner.search
	search.batchMu.Lock()
	post("subscribe_search_all", f.token, 409)
	search.batchMu.Unlock()
	release, failure := search.feeds.acquireScan(t.Context())
	if failure != nil {
		t.Fatal(failure)
	}
	post("rssdownload", f.token, 409)
	release()
	post("rssdownload", f.token, 200)
	waitManualService(f)
	if f.adds != 1 || f.queries != 0 {
		t.Fatal(f.adds, f.queries)
	}
}
