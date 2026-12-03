//go:build linux || darwin

package httpserver

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/database"
	"github.com/0xforee/nas-tools/backend/internal/notificationconfig"
	"github.com/0xforee/nas-tools/backend/internal/sitesignin"
)

func TestChatCacheCommandsFromWechatMenuAndSlackShortcut(t *testing.T) {
	f := newLoginFixture(t, nil)
	if err := database.PrepareApplicationDatabases(filepath.Dir(f.path)); err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte("k"), 32)
	wechat, _ := json.Marshal(map[string]string{"corpid": "fixture-corp", "encodingAESKey": base64.RawStdEncoding.EncodeToString(key), "token": "fixture-wechat", "adminUser": "owner"})
	for _, ch := range []notificationconfig.Channel{
		{Name: "WeCom", Type: "wechat", Config: string(wechat)},
		{Name: "Slack", Type: "slack", Config: `{"app_token":"fixture-app","bot_token":"fixture-bot"}`},
	} {
		ch.Enabled, ch.Interactive, ch.Switches = 1, 1, "[]"
		if _, err := f.signin.channels.Save(t.Context(), ch); err != nil {
			t.Fatal(err)
		}
	}
	check := func(host, path, body string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.RemoteAddr = host
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if _, _, err := f.signin.remoteControl(t.Context()); err != nil {
		t.Fatal(err)
	}
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	path, body := encryptedWechatMenu(t, key, stamp, "guest", "_2_2")
	check("127.0.0.1:1000", path, body, 403)
	path, body = encryptedWechatMenu(t, key, stamp, "owner", "_2_2")
	check("127.0.0.1:1000", path, body, 200)
	check("127.0.0.1:1000", path, body, 200)
	path = "/slack?apikey=native-site-login-fixture"
	body = fmt.Sprintf(`{"type":"shortcut","trigger_id":"shortcut1","action_ts":"%s.0","callback_id":"/trh","user":{"id":"U1234"}}`, stamp)
	check("192.0.2.1:1000", path, body, 403)
	check("127.0.0.1:1000", path, body, 200)
	db, err := sql.Open("sqlite", f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	err = db.QueryRow(`SELECT COUNT(*) FROM GO_NOTIFICATION_DELIVERIES d JOIN GO_BUSINESS_EVENTS e ON e.ID=d.EVENT_ID JOIN GO_BUSINESS_EVENT_DATA v ON v.EVENT_ID=e.ID
		WHERE (d.CHANNEL_TYPE='wechat' AND e.KIND='transfer_cache_ack' AND json_extract(v.DATA,'$.user_id')='owner')
		OR (d.CHANNEL_TYPE='slack' AND e.KIND='rss_cache_ack' AND json_extract(v.DATA,'$.user_id')='U1234')`).Scan(&n)
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
}

func TestChatCacheCommandsThroughStandaloneCallbacks(t *testing.T) {
	f := newLoginFixture(t, nil)
	if err := database.PrepareApplicationDatabases(filepath.Dir(f.path)); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := f.api.config.Update(map[string]any{"app.domain": "https://fixture.test", "laboratory.telegram_domain": "http://telegram.test"}); err != nil {
		t.Fatal(err)
	}
	for _, channel := range []notificationconfig.Channel{
		{Name: "Synology", Type: "synologychat", Config: `{"token":"fixture","webhook_url":"https://syno.test/bot"}`},
		{Name: "Telegram", Type: "telegram", Config: `{"token":"12345:fixture-token","admin_ids":"42","user_ids":"43","webhook":true}`},
		{Name: "Incomplete Slack", Type: "slack", Config: `{}`},
	} {
		channel.Enabled, channel.Interactive, channel.Switches = 1, 1, "[]"
		if _, err := f.signin.channels.Save(ctx, channel); err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite", f.path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	count := func(table string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != want {
			t.Fatalf("%s: got %d want %d: %v", table, n, want, err)
		}
	}
	exec(`INSERT INTO TRANSFER_BLACKLIST(PATH) VALUES('/fixture/movie');
INSERT INTO SYNC_HISTORY(PATH) VALUES('/fixture/movie');
INSERT INTO TRANSFER_HISTORY(ID) VALUES(901);
INSERT INTO RSS_TORRENTS(TITLE) VALUES('Fixture');
INSERT INTO RSS_TV_EPISODES(RSSID) VALUES('Fixture');`)
	scope, sources, err := f.signin.remoteControl(ctx)
	if err != nil || scope.Scope.PluginDigest != sitesignin.ChatReceiver || len(sources) != 2 {
		t.Fatal(scope.Scope.PluginDigest, len(sources), err)
	}
	handler := f.handler
	request := func(path, body string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:1234"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	stamp := time.Now().Unix()
	const key = "?apikey=native-site-login-fixture"
	synology := func(token, command string, want int) {
		t.Helper()
		body := url.Values{"token": {token}, "user_id": {"7"}, "username": {"fixture"}, "post_id": {"p1"}, "text": {command}, "timestamp": {strconv.FormatInt(stamp, 10)}}
		request("/synology"+key, body.Encode(), want)
	}
	telegram := func(user int, want int) {
		t.Helper()
		request("/telegram"+key, fmt.Sprintf(`{"update_id":31,"message":{"date":%d,"text":"/trh","from":{"id":%d}}}`, stamp, user), want)
	}
	synology("wrong", "/tbl", 403)
	telegram(43, 403)
	count("TRANSFER_BLACKLIST", 1)
	count("RSS_TORRENTS", 1)
	synology("fixture", "/tbl", 200)
	count("SYNC_HISTORY", 0)
	count("TRANSFER_BLACKLIST", 0)
	count("TRANSFER_HISTORY", 1)
	count("RSS_TORRENTS", 1)
	// If the second cache table fails to clear, the first table, command
	// receipt and reply must roll back together. Telegram can retry the ID.
	exec(`CREATE TRIGGER keep_episode BEFORE DELETE ON RSS_TV_EPISODES BEGIN SELECT RAISE(ABORT,'fixture failure'); END`)
	telegram(42, 503)
	count("RSS_TORRENTS", 1)
	count("RSS_TV_EPISODES", 1)
	count("GO_CHAT_CACHE_COMMANDS", 1)
	exec("DROP TRIGGER keep_episode")
	telegram(42, 200)
	count("RSS_TORRENTS", 0)
	count("RSS_TV_EPISODES", 0)
	exec(`INSERT INTO RSS_TORRENTS(TITLE) VALUES('new'); INSERT INTO TRANSFER_BLACKLIST(PATH) VALUES('new')`)
	var replies []string
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "syno.test":
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			var v struct {
				Text  string
				Users []int `json:"user_ids"`
			}
			if err := json.Unmarshal([]byte(r.Form.Get("payload")), &v); err != nil || len(v.Users) != 1 || v.Users[0] != 7 || !strings.Contains(v.Text, "转移缓存") {
				t.Fatal(v, err)
			}
			replies = append(replies, "synology")
			return jsonResponse(r, `{"success":true}`), nil
		case "telegram.test":
			if err := r.ParseForm(); err != nil || r.Form.Get("chat_id") != "42" || !strings.Contains(r.Form.Get("text"), "RSS缓存") {
				t.Fatal(r.Form, err)
			}
			replies = append(replies, "telegram")
			return jsonResponse(r, `{"ok":true,"result":{"message_id":90}}`), nil
		}
		return nil, fmt.Errorf("unexpected request to %s", r.URL.Host)
	})
	var runner *rssRunAPI
	handler, err = buildHandler(config.Config{DisableLegacy: true, ApplicationConfigPath: f.configPath}, transport, &runner)
	if err != nil {
		t.Fatal(err)
	}
	synology("fixture", "/tbl", 200)
	telegram(42, 200)
	count("TRANSFER_BLACKLIST", 1)
	count("RSS_TORRENTS", 1)
	count("GO_CHAT_CACHE_COMMANDS", 2)
	if err := runner.notifications.tick(ctx); err != nil {
		t.Fatal(err)
	}
	if err := runner.notifications.tick(ctx); err != nil || len(replies) != 2 {
		t.Fatal(replies, err)
	}
}
