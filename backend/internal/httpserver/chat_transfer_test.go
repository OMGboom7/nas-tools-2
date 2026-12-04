//go:build linux || darwin

package httpserver

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/notificationconfig"
)

func TestChatTransferReviewedTasks(t *testing.T) {
	for _, scenario := range []string{"copy", "move", "changed-task", "changed-config", "missing-task", "empty"} {
		t.Run(scenario, func(t *testing.T) {
			mode := "copy"
			if scenario == "move" {
				mode = "move"
			}
			f, _, target, wire := downloadMonitorFixture(t, "qbittorrent", mode, false)
			wire.manualPause = true
			if scenario == "missing-task" {
				missing := strings.Repeat("c", 40)
				wire.ids = append(wire.ids, missing)
				transport := f.transport
				f.transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if r.URL.Query().Get("hashes") == missing {
						return jsonResponse(r, "[]"), nil
					}
					return transport.RoundTrip(r)
				})
			}
			if mode == "move" {
				wire.batch.opts.state = "stalledUP"
			}
			if scenario == "empty" {
				wire.ids = nil
			}
			restart := func() {
				t.Helper()
				var err error
				f.handler, err = buildHandler(config.Config{ApplicationConfigPath: f.path, DisableLegacy: true}, f.transport, &f.runner)
				if err != nil {
					t.Fatal(err)
				}
			}
			restart()
			ctx := t.Context()
			key := bytes.Repeat([]byte("k"), 32)
			options, _ := json.Marshal(map[string]string{"corpid": "fixture-corp", "encodingAESKey": base64.RawStdEncoding.EncodeToString(key), "token": "fixture-wechat", "adminUser": "owner"})
			if _, err := f.runner.siteSignin.channels.Save(ctx, notificationconfig.Channel{Name: "WeCom", Type: "wechat", Config: string(options), Enabled: 1, Interactive: 1, Switches: "[]"}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := f.runner.siteSignin.remoteControl(ctx); err != nil {
				t.Fatal(err)
			}
			stamp := strconv.FormatInt(time.Now().Unix(), 10)
			menu := func(user string, want int) {
				t.Helper()
				path, body := encryptedWechatMenu(t, key, stamp, user, "_0_0")
				w := httptest.NewRecorder()
				f.handler.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
				if w.Code != want {
					t.Fatal(w.Code, w.Body.String())
				}
			}
			menu("guest", 403)
			menu("owner", 200)
			menu("owner", 200)
			tick := func() {
				t.Helper()
				if err := chatJobs["/ptt"].tick(ctx, f.runner.siteSignin); err != nil {
					t.Fatal(err)
				}
			}
			state := func(want string) string {
				t.Helper()
				var id, s string
				if err := f.db.QueryRow("SELECT ID,STATE FROM GO_CHAT_TRANSFERS").Scan(&id, &s); err != nil || s != want {
					t.Fatal(s, want, err)
				}
				return id
			}
			restart()
			tick()
			if scenario == "empty" {
				state("finished")
				return
			}
			id := state("needs_review")
			if scenario == "missing-task" {
				var body string
				if err := f.db.QueryRow("SELECT BODY FROM GO_BUSINESS_EVENTS WHERE KIND='chat_transfer_review'").Scan(&body); err != nil || !strings.Contains(body, "1 个任务未能核对") {
					t.Fatal(body, err)
				}
			}
			url := "/api/v1/organization/downloads/chat/" + id
			request := func(method, token, body string, want int) string {
				t.Helper()
				r := nativeJSONRequest(f.handler, method, url, token, body)
				if r.Code != want {
					t.Fatal(r.Code, r.Body.String())
				}
				return r.Body.String()
			}
			request("POST", "", "{}", 401)
			request("HEAD", f.token, "", 405)
			if got := request("GET", f.token, "", 200); !strings.Contains(got, completionHash) {
				t.Fatal(got)
			}
			request("POST", f.token, "{}", 409)
			if wire.batch.markCalls+wire.batch.removeCalls+wire.pauseCalls != 0 {
				t.Fatal("mutated before approval")
			}
			consent := `{"confirmOldExecutorsStopped":true}`
			if mode == "move" {
				request("POST", f.token, consent, 409)
				consent = `{"confirmOldExecutorsStopped":true,"confirmPauseTasks":true,"confirmTaskRemoval":true,"confirmSourceRemoval":true}`
			}
			request("POST", f.token, consent, 200)
			request("POST", f.token, consent, 409)
			wire.ids = append(wire.ids, strings.Repeat("b", 40))
			switch scenario {
			case "changed-task":
				wire.batch.opts.labels = []string{"NASTOOL", "changed"}
			case "changed-config":
				if _, err := f.db.Exec("UPDATE DOWNLOADER SET NAME='different' WHERE ID=1"); err != nil {
					t.Fatal(err)
				}
			}
			restart()
			tick()
			if scenario == "changed-task" || scenario == "changed-config" {
				want := "failed"
				if scenario == "changed-config" {
					want = "cancelled"
				}
				state(want)
				if wire.batch.markCalls+wire.batch.removeCalls+wire.pauseCalls != 0 {
					t.Fatal("mutated changed scope")
				}
				return
			}
			state("finished")
			b, err := f.runner.organizer.jobs.FindDownloadBatch(ctx, "1", completionHash)
			if err != nil || b.State != "completed" || b.Origin.Actor != "admin" || len(b.Jobs) != 1 {
				t.Fatal(b, err)
			}
			j, err := f.runner.organizer.jobs.Get(ctx, b.Jobs[0])
			if err != nil || len(j.Items) != 2 {
				t.Fatal(j, err)
			}
			for _, item := range j.Items {
				assertOrganizationMoveBytes(t, filepath.Join(target, item.Target), "original-media")
			}
			restart()
			menu("owner", 200)
			tick()
			state("finished")
			request("POST", f.token, consent, 409)
			if wire.batch.markCalls+wire.batch.removeCalls != 1 || (wire.pauseCalls == 1) != (mode == "move") {
				t.Fatal(wire.batch.markCalls, wire.batch.removeCalls, wire.pauseCalls)
			}
		})
	}
}
