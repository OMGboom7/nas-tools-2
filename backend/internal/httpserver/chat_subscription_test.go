//go:build linux || darwin

package httpserver

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/notificationconfig"
)

func TestChatSubscriptionCommands(t *testing.T) {
	for _, tc := range []struct{ command, menu string }{{"/ssa", "_0_3"}, {"/rss", "_0_2"}} {
		t.Run(tc.command[1:], func(t *testing.T) {
			var f *subscriptionRunFixture
			if tc.command == "/rss" {
				f = newSubscriptionFeedFixture(t, false, "", func(r *http.Request) (*http.Response, error) {
					return jsonResponse(r, "<rss><channel>"+subscriptionFeedItem("Movie.2026.1080p.WEB-DL", testMagnet, "", "")+"</channel></rss>"), nil
				})
			} else {
				f = newSubscriptionRunFixture(t)
				if _, err := f.db.Exec("UPDATE RSS_MOVIES SET STATE='R'; INSERT INTO RSS_MOVIES(ID,NAME,STATE,FUZZY_MATCH) VALUES(3,'Fuzzy','R',1)"); err != nil {
					t.Fatal(err)
				}
			}
			key := bytes.Repeat([]byte("k"), 32)
			options, _ := json.Marshal(map[string]string{"corpid": "fixture-corp", "encodingAESKey": base64.RawStdEncoding.EncodeToString(key), "token": "fixture-wechat", "adminUser": "owner"})
			channel := notificationconfig.Channel{Name: "WeCom", Type: "wechat", Config: string(options), Enabled: 1, Interactive: 1, Switches: "[]"}
			if _, err := f.runner.siteSignin.channels.Save(t.Context(), channel); err != nil {
				t.Fatal(err)
			}

			if _, _, err := f.runner.siteSignin.remoteControl(t.Context()); err != nil {
				t.Fatal(err)
			}
			stamp := strconv.FormatInt(time.Now().Unix(), 10)
			menu := func(user string, want int) {
				t.Helper()
				path, body := encryptedWechatMenu(t, key, stamp, user, tc.menu)
				req := httptest.NewRequest("POST", path, strings.NewReader(body))
				w := httptest.NewRecorder()
				f.handler.ServeHTTP(w, req)
				if w.Code != want {
					t.Fatal(w.Code, w.Body.String())
				}
			}
			count := func(query string, want int, args ...any) {
				t.Helper()
				var n int
				if err := f.db.QueryRow(query, args...).Scan(&n); err != nil || n != want {
					t.Fatal(query, n, want, err)
				}
			}
			menu("guest", 403)
			menu("owner", 200)
			menu("owner", 200)
			spec := chatJobs[tc.command]
			count("SELECT COUNT(*) FROM "+spec.table+" WHERE STATE='queued'", 1)
			if tc.command == "/ssa" {
				// A fresh process must consume the menu click even with timers off.
				if err := config.NewStore(f.path).Update(map[string]any{"pt.search_rss_interval": 0}); err != nil {
					t.Fatal(err)
				}
				var err error
				f.handler, err = buildHandler(config.Config{ApplicationConfigPath: f.path, DisableLegacy: true}, f.transport, &f.runner)
				if err != nil {
					t.Fatal(err)
				}
			}
			tick := func() {
				t.Helper()
				if err := spec.tick(t.Context(), f.runner.siteSignin); err != nil {
					t.Fatal(err)
				}
			}
			tick()
			menu("owner", 200)
			tick()
			count("SELECT COUNT(*) FROM "+spec.table+" WHERE STATE='finished'", 1)
			count("SELECT COUNT(*) FROM RSS_HISTORY WHERE TMDBID='100'", 1)
			count("SELECT COUNT(*) FROM GO_BUSINESS_EVENTS e JOIN GO_BUSINESS_EVENT_DATA d ON e.ID=d.EVENT_ID WHERE e.KIND IN (?,?) AND json_extract(d.DATA,'$.user_id')='owner'", 2, spec.event+"_ack", spec.event+"_result")
			queries := 0
			if tc.command == "/ssa" {
				queries = 1
				count("SELECT COUNT(*) FROM RSS_MOVIES WHERE ID=3", 1)
				count("SELECT COUNT(*) FROM RSS_TVS WHERE ID=2 AND STATE='D'", 1)
			}
			if f.adds != 1 || f.queries != queries {
				t.Fatal("download submissions / index searches", f.adds, f.queries)
			}
		})
	}
}

func TestChatSubscriptionSearchReportsUnknownDownload(t *testing.T) {
	f := newSubscriptionRunFixture(t)
	if _, err := f.db.Exec("UPDATE RSS_MOVIES SET STATE='R'"); err != nil {
		t.Fatal(err)
	}
	f.addError = true
	api := f.runner.siteSignin
	state, _ := runChatSubscriptionSearch(api, t.Context(), "")
	if state != "failed" || f.adds != 1 {
		t.Fatal(state, f.adds)
	}
	api.subscriptions.batchMu.Lock()
	defer api.subscriptions.batchMu.Unlock()
	state, _ = runChatSubscriptionSearch(api, t.Context(), "")
	if state != "busy" || f.adds != 1 {
		t.Fatal(state, f.adds)
	}
}
