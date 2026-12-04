//go:build linux || darwin

package httpserver

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/notificationconfig"
)

func TestChatRedoExecutesPendingAndHandsOffMove(t *testing.T) {
	for _, mode := range []string{"copy", "move"} {
		t.Run(mode, func(t *testing.T) {
			f, source, target, _ := unknownFixture(t, mode)
			ctx := t.Context()
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := f.db.Exec(q, args...); err != nil {
					t.Fatal(err)
				}
			}
			count := func(q string, want int) {
				t.Helper()
				var n int
				if err := f.db.QueryRow(q).Scan(&n); err != nil || n != want {
					t.Fatal(q, n, want, err)
				}
			}
			exec("INSERT INTO TRANSFER_UNKNOWN VALUES(8,?,'','','Y'),(9,'','','','N')", source)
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
				path, body := encryptedWechatMenu(t, key, stamp, user, "_1_2")
				w := httptest.NewRecorder()
				f.handler.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
				if w.Code != want {
					t.Fatal(w.Code, w.Body.String())
				}
			}
			menu("guest", 403)
			menu("owner", 200)
			count("SELECT COUNT(*) FROM GO_CHAT_REDO_RECORDS", 1)
			exec("INSERT INTO TRANSFER_UNKNOWN VALUES(10,?,'','','N')", source)
			var err error
			f.handler, err = buildHandler(config.Config{ApplicationConfigPath: f.path, DisableLegacy: true}, f.transport, &f.runner)
			if err != nil {
				t.Fatal(err)
			}
			tick := func() {
				t.Helper()
				if err := chatJobs["/utf"].tick(ctx, f.runner.siteSignin); err != nil {
					t.Fatal(err)
				}
			}
			tick()
			var job string
			if err := f.db.QueryRow("SELECT ID FROM GO_CHAT_REDO").Scan(&job); err != nil {
				t.Fatal(err)
			}
			if mode == "move" {
				count("SELECT COUNT(*) FROM GO_CHAT_REDO WHERE STATE='needs_review'", 1)
				count("SELECT COUNT(*) FROM GO_ORGANIZATION_JOBS", 0)
				assertOrganizationMoveBytes(t, filepath.Join(source, "Movie.2026.1080p.mkv"), "original-media")
				endpoint := "/api/v1/organization/unknown/redo"
				list := func(token string) *httptest.ResponseRecorder {
					return nativeJSONRequest(f.handler, "GET", endpoint+"/chat/"+job, token, "")
				}
				if list("").Code != 401 || !strings.Contains(list(f.token).Body.String(), `"ids":["7"]`) {
					t.Fatal("invalid review list")
				}
				input := map[string]any{"chatRequest": job, "flag": "unidentification", "ids": []string{"7"}}
				request := func(path string) *httptest.ResponseRecorder {
					raw, _ := json.Marshal(input)
					return nativeJSONRequest(f.handler, "POST", endpoint+path, f.token, string(raw))
				}
				var review struct{ Data legacyRedoReview }
				w := request("/plan")
				if json.Unmarshal(w.Body.Bytes(), &review) != nil || len(review.Data.Items) != 1 || review.Data.Items[0].Plan == nil {
					t.Fatal(w.Body.String())
				}
				input["reviewFingerprint"] = review.Data.Fingerprint
				if w = request(""); w.Code != 400 {
					t.Fatal("missing move consent", w.Code, w.Body.String())
				}
				exec("UPDATE TRANSFER_UNKNOWN SET PATH=? WHERE ID=7", source+"/changed")
				if w := list(f.token); !strings.Contains(w.Body.String(), `"ids":[]`) {
					t.Fatal(w.Body.String())
				}
				input["confirmSourceRemoval"] = true
				if w = request(""); w.Code != 409 {
					t.Fatal("changed record accepted", w.Code, w.Body.String())
				}
				exec("UPDATE TRANSFER_UNKNOWN SET PATH=? WHERE ID=7", source)
				if w = request(""); w.Code != 200 || !strings.Contains(w.Body.String(), `"success":true`) {
					t.Fatal(w.Code, w.Body.String())
				}
				if _, err := os.Stat(filepath.Join(source, "Movie.2026.1080p.mkv")); !os.IsNotExist(err) {
					t.Fatal("move source remains", err)
				}
				if w := list(f.token); !strings.Contains(w.Body.String(), `"ids":[]`) {
					t.Fatal(w.Body.String())
				}
			} else {
				count("SELECT COUNT(*) FROM GO_CHAT_REDO WHERE STATE='finished'", 1)
				assertOrganizationMoveBytes(t, filepath.Join(source, "Movie.2026.1080p.mkv"), "original-media")
			}
			if unknownState(t, f, 7) != "Y" || unknownState(t, f, 10) != "N" {
				t.Fatal("unexpected unknown record state")
			}
			var saved string
			if err = f.db.QueryRow("SELECT ID FROM GO_ORGANIZATION_JOBS").Scan(&saved); err != nil {
				t.Fatal(err)
			}
			for _, item := range organizationReadMoveJob(t, f, saved).Items {
				assertOrganizationMoveBytes(t, filepath.Join(target, item.Target), "original-media")
			}
			menu("owner", 200)
			tick()
			count("SELECT COUNT(*) FROM TRANSFER_HISTORY", 1)
			count("SELECT COUNT(*) FROM GO_CHAT_REDO", 1)
		})
	}
}
