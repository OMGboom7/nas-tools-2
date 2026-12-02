package httpserver

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
)

func TestDownloadProgressRoutesAndSelection(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef01234567"
	other := strings.Repeat("a", 40)
	dir := t.TempDir()
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "qb.invalid:8080" {
			t.Fatalf("unexpected destination %s", r.URL)
		}
		switch r.URL.Path {
		case "/api/v2/auth/login":
			return jsonResponse(r, "Ok."), nil
		case "/api/v2/torrents/info":
			if r.URL.Query().Has("hashes") && r.URL.Query().Get("hashes") != hash+"|"+other {
				t.Fatal(r.URL)
			}
			return jsonResponse(r, fmt.Sprintf(`[{"hash":%q,"name":"raw release","progress":0.426,"eta":90,"tags":"me, NASTOOL"},{"hash":%q,"name":"unrelated","tags":"NOT_NASTOOL"}]`, hash, other)), nil
		}
		t.Fatal(r.URL)
		return nil, nil
	})
	mixed, _, token := nativeSiteFixtureAt(t, dir, transport)
	path := filepath.Join(dir, "config.yaml")
	pure, err := newHandler(config.Config{ApplicationConfigPath: path, DisableLegacy: true}, transport)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`INSERT INTO DOWNLOADER (ID,ENABLED,TYPE,ONLY_NASTOOL,CONFIG) VALUES (3,1,'qbittorrent',1,'{"host":"qb.invalid","port":8080}'); INSERT INTO SYSTEM_DICT(TYPE,KEY,VALUE) VALUES ('SystemConfig','DefaultDownloader','3')`); err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`{"cmd":"pt_info","data":{"ids":[%q,%q],"force_list":true}}`, hash, other)
	for _, h := range []http.Handler{mixed, pure} {
		for _, auth := range []string{"", "forged"} {
			if w := nativeJSONRequest(h, "POST", "/do", auth, data); w.Code != 401 {
				t.Fatal(w.Code, w.Body.String())
			}
		}
		if w := performFormRequest(h, "/api/v1/download/info", "invalid", url.Values{"ids": {hash}}); w.Code != 401 {
			t.Fatal(w.Code)
		}
		for _, force := range []bool{false, true} {
			w := performFormRequest(h, "/api/v1/download/now", token, url.Values{"force_list": {fmt.Sprint(force)}})
			if w.Code != 200 || !strings.Contains(w.Body.String(), "raw release") || strings.Contains(w.Body.String(), "unrelated") != force {
				t.Fatal(w.Body.String())
			}
		}
		if w := performFormRequest(h, "/api/v1/download/info", token, nil); w.Code != 400 {
			t.Fatal(w.Code)
		}
		rest := performFormRequest(h, "/api/v1/download/info", token, url.Values{"ids": {hash + "|" + other}})
		cmd := nativeJSONRequest(h, "POST", "/do", token, data)
		for _, body := range []string{rest.Body.String(), cmd.Body.String()} {
			if strings.Contains(body, "unrelated") || !strings.Contains(body, `"name":"raw release"`) || !strings.Contains(body, `"progress":42.6`) || !strings.Contains(body, "↓0.0BB/s ↑0.0BB/s 2分") {
				t.Fatal(body)
			}
		}
		if cmd.Code != 200 || !strings.Contains(cmd.Body.String(), `"retcode":0`) || rest.Code != 200 || !strings.Contains(rest.Body.String(), `"data":{"torrents"`) {
			t.Fatal(rest.Body.String(), cmd.Body.String())
		}
	}
	if _, err = db.Exec("UPDATE DOWNLOADER SET ENABLED=0 WHERE ID=3"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := DownloadProgressCommand(t.Context(), path, strings.NewReader(`{"downloader_id":"3","ids":[]}`), &out); err != nil || strings.TrimSpace(out.String()) != "[]" {
		t.Fatal(err, out.String())
	}
}

func TestDownloadProgressProtocolRows(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef01234567"
	tests := []struct {
		kind, config string
		responses    map[string]string
		want         string
	}{
		{"transmission", `{"host":"client.invalid"}`, map[string]string{"/transmission/rpc": `{"result":"success","arguments":{"torrents":[{"id":9,"hashString":"` + hash + `","name":"queued","status":3,"percentDone":0.425,"labels":["NASTOOL"]},{"hashString":"` + hash + `","name":"stopped","status":0,"labels":["NASTOOL"]}]}}`}, `[{"id":"` + hash + `","name":"queued","progress":42,"site_url":"http://client.invalid","speed":"↓0.0BB/s ↑0.0BB/s","state":"Downloading"}]`},
		{"aria2", `{"host":"client.invalid","port":6800}`, map[string]string{"aria2.tellActive": `{"jsonrpc":"2.0","id":"nastool-active","result":[]}`, "aria2.tellWaiting": `{"jsonrpc":"2.0","id":"nastool-waiting","result":[{"gid":"0123456789abcdef","status":"paused","totalLength":"100","completedLength":"44","downloadSpeed":"0","uploadSpeed":"0","files":[{"path":"/unrelated"}]}]}`}, `[{"id":"0123456789abcdef","name":null,"progress":40,"speed":"已暂停","state":"Stoped"}]`},
		{"pan115", `{"cookie":"UID=fixture"}`, map[string]string{"/web/lixian/": `{"state":true,"count":1,"page_count":1,"tasks":[{"status":1,"info_hash":"` + hash + `","name":"offline","percentDone":45.125,"peers":0,"rateDownload":"1.5 MiB"}]}`}, `[{"id":"` + hash + `","name":"offline","progress":45.1,"speed":"↓0.0BB/s ↑1.5MB/s","state":"Downloading"}]`},
		{"pikpak", `{"username":"fixture","password":"fixture"}`, map[string]string{"/v1/shield/captcha/init": `{"captcha_token":"fixture"}`, "/v1/auth/signin": `{"access_token":"fixture","sub":"User_A"}`, "/drive/v1/tasks": `{"tasks":[{"id":"Task_A","file_id":"File_X","file_name":"cloud","phase":"PHASE_TYPE_RUNNING"}]}`}, `[{"file_id":"File_X","id":"Task_A","name":"cloud","nomenu":true,"noprogress":true}]`},
	}
	for _, tc := range tests {
		t.Run(tc.kind, func(t *testing.T) {
			transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				key := r.URL.Path
				if key == "/jsonrpc" {
					var rpc struct{ Method string }
					if json.NewDecoder(r.Body).Decode(&rpc) != nil {
						t.Fatal("invalid RPC")
					}
					key = rpc.Method
				}
				body, ok := tc.responses[key]
				if !ok {
					t.Fatal("unexpected request", r.URL, key)
				}
				return jsonResponse(r, body), nil
			})
			service := downloadService{client: &http.Client{Transport: transport}}
			result, err := service.pollProgress(t.Context(), downloaderconfig.Downloader{Type: tc.kind, Config: tc.config, Enabled: 1, OnlyNastool: 1}, map[string]bool{"9": true}, false)
			b, _ := json.Marshal(result)
			if err != nil || string(b) != tc.want {
				t.Fatal(err, string(b))
			}
		})
	}
}
