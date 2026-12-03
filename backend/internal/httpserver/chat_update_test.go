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
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/maintenance"
	"github.com/0xforee/nas-tools/backend/internal/notificationconfig"
)

func TestChatSystemUpdateWechatMenuAndTelegramAdmin(t *testing.T) {
	f := newLoginFixture(t, nil)
	if err := f.api.config.Update(map[string]any{"app.domain": "https://fixture.test"}); err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte("k"), 32)
	options, _ := json.Marshal(map[string]string{"corpid": "fixture-corp", "encodingAESKey": base64.RawStdEncoding.EncodeToString(key), "token": "fixture-wechat", "adminUser": "owner"})
	for _, ch := range []notificationconfig.Channel{
		{Name: "WeCom", Type: "wechat", Config: string(options)},
		{Name: "Telegram", Type: "telegram", Config: `{"token":"12345:fixture-token","admin_ids":"42","user_ids":"43","webhook":true}`},
	} {
		ch.Enabled, ch.Interactive, ch.Switches = 1, 1, "[]"
		if _, err := f.signin.channels.Save(t.Context(), ch); err != nil {
			t.Fatal(err)
		}
	}
	var runner *rssRunAPI
	calls := 0
	h, err := buildRuntimeRoutes(config.Config{DisableLegacy: true, ApplicationConfigPath: f.configPath}, http.DefaultTransport, &runner, func(update bool) error {
		if !update {
			t.Error("restart without update")
		}
		calls++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := runner.siteSignin.remoteControl(t.Context()); err != nil {
		t.Fatal(err)
	}
	check := func(path, body string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:1234"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(path, w.Code, w.Body.String())
		}
		if err := runner.siteSignin.chatUpdateTick(t.Context(), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	path, body := encryptedWechatMenu(t, key, stamp, "guest", "_2_1")
	check(path, body, 403)
	path, body = encryptedWechatMenu(t, key, stamp, "owner", "_2_1")
	check(path, body, 200)
	check(path, body, 200)
	const telegram = "/telegram?apikey=native-site-login-fixture"
	for _, tc := range []struct{ user, want int }{{43, 403}, {42, 200}, {42, 200}} {
		check(telegram, fmt.Sprintf(`{"update_id":42,"message":{"date":%s,"text":"/udt","from":{"id":%d}}}`, stamp, tc.user), tc.want)
	}
	if calls != 2 {
		t.Fatal("update calls", calls)
	}
}

func TestChatSystemUpdateAcrossRestart(t *testing.T) {
	f := newLoginFixture(t, nil)
	ctx := t.Context()
	channel := notificationconfig.Channel{Name: "Synology", Type: "synologychat", Config: `{"token":"fixture","webhook_url":"http://syno.test/bot"}`, Enabled: 1, Interactive: 1, Switches: "[]"}
	var err error
	channel.ID, err = f.signin.channels.Save(ctx, channel)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", f.path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var runner *rssRunAPI
	h := f.handler
	start := func(request func(bool) error) {
		t.Helper()
		h, err = buildRuntimeRoutes(config.Config{DisableLegacy: true, ApplicationConfigPath: f.configPath}, http.DefaultTransport, &runner, request)
		if err != nil {
			t.Fatal(err)
		}
	}
	post := func(id, token string, want int) {
		t.Helper()
		form := url.Values{"token": {token}, "user_id": {"7"}, "username": {"tester"}, "post_id": {id}, "text": {"/udt"}, "timestamp": {strconv.FormatInt(time.Now().Unix(), 10)}}
		req := httptest.NewRequest("POST", "/synology?apikey=native-site-login-fixture", strings.NewReader(form.Encode()))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	count := func(query string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(query).Scan(&n); err != nil || n != want {
			t.Fatal(query, n, want, err)
		}
	}
	tick := func() {
		t.Helper()
		if err := runner.siteSignin.chatUpdateTick(ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	post("first", "fixture", 503)
	var calls atomic.Int32
	start(func(bool) error { calls.Add(1); return nil })
	post("first", "bad", 403)
	post("first", "fixture", 200)
	post("first", "fixture", 200)
	post("second", "fixture", 200)
	count("SELECT COUNT(*) FROM GO_CHAT_UPDATES WHERE STATE='queued'", 1)
	count("SELECT COUNT(*) FROM GO_BUSINESS_EVENTS WHERE KIND='system_update_ack'", 1)
	count("SELECT COUNT(*) FROM GO_BUSINESS_EVENTS WHERE BODY='已有系统更新请求正在处理。'", 1)
	entered, release := make(chan struct{}), make(chan struct{})
	var released atomic.Bool
	unblock := func() {
		if released.CompareAndSwap(false, true) {
			close(release)
		}
	}
	defer unblock()
	start(func(update bool) error {
		if !update {
			return fmt.Errorf("unexpected restart request")
		}
		if calls.Add(1) == 1 {
			close(entered)
		}
		<-release
		return maintenance.ErrManualUpdate
	})
	done := make(chan error, 1)
	go func() { done <- runner.siteSignin.chatUpdateTick(ctx, time.Now()) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("update did not start")
	}
	tick() // A second worker must leave the active update alone.
	count("SELECT COUNT(*) FROM GO_CHAT_UPDATES WHERE STATE='running'", 1)
	unblock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	count("SELECT COUNT(*) FROM GO_CHAT_UPDATES WHERE STATE='manual'", 1)
	count("SELECT COUNT(*) FROM GO_BUSINESS_EVENTS WHERE KIND='system_update_result' AND BODY LIKE '%容器镜像%'", 1)
	count(`SELECT COUNT(*) FROM GO_NOTIFICATION_DELIVERIES d JOIN GO_BUSINESS_EVENT_DATA v ON d.EVENT_ID=v.EVENT_ID
		WHERE d.CHANNEL_TYPE='synologychat' AND json_extract(v.DATA,'$.user_id')='7'`, 3)
	start(func(bool) error { calls.Add(1); return nil })
	post("first", "fixture", 200)
	tick()
	post("third", "fixture", 200)
	channel.Config = `{"token":"rotated","webhook_url":"http://syno.test/bot"}`
	if _, err := runner.siteSignin.channels.Save(ctx, channel); err != nil {
		t.Fatal(err)
	}
	tick()
	count("SELECT COUNT(*) FROM GO_CHAT_UPDATES WHERE STATE='cancelled'", 1)
	post("fourth", "rotated", 200)
	if _, err := db.Exec("UPDATE GO_CHAT_UPDATES SET STATE='running' WHERE STATE='queued'"); err != nil {
		t.Fatal(err)
	}
	tick()
	count("SELECT COUNT(*) FROM GO_CHAT_UPDATES WHERE STATE='interrupted'", 1)
	if calls.Load() != 1 {
		t.Fatal("repeated package update", calls.Load())
	}
	post("fifth", "rotated", 200)
	tick()
	count("SELECT COUNT(*) FROM GO_CHAT_UPDATES WHERE STATE='finished'", 1)
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}
