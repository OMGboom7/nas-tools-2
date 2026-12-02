package httpserver

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/downloadhistory"
)

func TestClassicWebCloudReceipt(t *testing.T) {
	for _, kind := range []string{"pan115", "pikpak"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "user.db")
			store, err := downloaderconfig.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			cfg := `{"cookie":"fixture"}`
			hash := strings.Repeat("a", 40)
			task, dir := hash, "/剧集"
			if kind == "pikpak" {
				cfg = `{"username":"fixture","password":"fixture"}`
				task, dir = "CaseSensitive_1", "Parent_ID"
			}
			item, err := store.Upsert(ctx, downloaderconfig.Downloader{Name: kind, Type: kind, Enabled: 1, Config: cfg, DownloadDir: "[]"})
			if err != nil {
				t.Fatal(err)
			}
			lost := false
			adds := 0
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Host + r.URL.Path {
				case "webapi.115.com/files/getid":
					if r.URL.Query().Get("path") != dir {
						t.Fatal(r.URL)
					}
					return jsonResponse(r, `{"state":true,"id":"12"}`), nil
				case "user.mypikpak.com/v1/shield/captcha/init":
					return jsonResponse(r, `{"captcha_token":"challenge"}`), nil
				case "user.mypikpak.com/v1/auth/signin":
					return jsonResponse(r, `{"access_token":"fixture-token","sub":"fixture"}`), nil
				case "api-drive.mypikpak.com/drive/v1/files":
					var v struct {
						ParentID string `json:"parent_id"`
					}
					if json.NewDecoder(r.Body).Decode(&v) != nil || v.ParentID != dir {
						t.Fatal(v)
					}
				case "115.com/web/lixian/":
					if r.URL.Query().Get("ac") != "add_task_urls" || r.ParseForm() != nil || r.PostForm.Get("wp_path_id") != "12" {
						t.Fatal(r.URL)
					}
				default:
					t.Fatal("unexpected request", r.URL)
				}
				adds++
				if lost {
					return jsonResponse(r, "{}"), nil
				}
				if kind == "pan115" {
					return jsonResponse(r, `{"state":true,"result":[{"info_hash":"`+hash+`"}]}`), nil
				}
				return jsonResponse(r, `{"task":{"id":"`+task+`"}}`), nil
			})}
			media := downloadhistory.Media{}
			for _, k := range strings.Fields("TITLE YEAR TYPE TMDBID SE VOTE POSTER OVERVIEW TORRENT ENCLOSURE SITE DESC") {
				media[k] = nil
			}
			title, id := "Movie", "123"
			media["TITLE"], media["TMDBID"] = &title, &id
			q := classicRequest{Downloader: item.ID, Channel: "WEB", Sender: "fixture", Source: "WEB", Title: title, ClientType: kind, Config: json.RawMessage(cfg), Directories: json.RawMessage("[]"), Directory: dir, Magnet: "magnet:?xt=urn:btih:" + hash, Notice: downloadhistory.Notice{Title: title, Source: "WEB"}, History: downloaderconfig.ClassicAcknowledgement{Media: media}}
			submit := func() map[string]any {
				t.Helper()
				body, err := json.Marshal(q)
				if err != nil {
					t.Fatal(err)
				}
				var out bytes.Buffer
				if err := submitClassicDownload(ctx, path, bytes.NewReader(body), &out, client); err != nil {
					t.Fatal(err)
				}
				var result map[string]any
				if json.Unmarshal(out.Bytes(), &result) != nil {
					t.Fatal(out.String())
				}
				return result
			}
			if r := submit(); r["task"] != task || r["reused"] != false {
				t.Fatal(r)
			}
			if r := submit(); r["task"] != task || r["reused"] != true || adds != 1 {
				t.Fatal(r, adds)
			}
			q.Magnet = "magnet:?xt=urn:btih:" + strings.Repeat("b", 40)
			lost = true
			if r := submit(); r["pending"] != true {
				t.Fatal(r)
			}
			if r := submit(); r["pending"] != true || adds != 2 {
				t.Fatal(r, adds)
			}
			q.Channel = "OTHER"
			if r := submit(); r["rejected"] != true || adds != 2 {
				t.Fatal(r)
			}
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var got string
			var count int
			if err := db.QueryRow("SELECT COUNT(*),DOWNLOAD_ID FROM DOWNLOAD_HISTORY WHERE TMDBID='123'").Scan(&count, &got); err != nil || count != 1 || got != task {
				t.Fatal(count, got, err)
			}
			if err := db.QueryRow("SELECT COUNT(*) FROM GO_BUSINESS_EVENTS WHERE KIND='download_start'").Scan(&count); err != nil || count != 1 {
				t.Fatal(count, err)
			}
		})
	}
}
