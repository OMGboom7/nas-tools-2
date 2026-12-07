package httpserver

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/mediaserver"
)

// These values are identifiers emitted by the classic configuration forms.
var connectionCommands = map[string]string{
	"app.mediaserver.client.emby|Emby":                "emby",
	"app.mediaserver.client.jellyfin|Jellyfin":        "jellyfin",
	"app.mediaserver.client.plex|Plex":                "plex",
	"app.downloader.client.qbittorrent|Qbittorrent":   "qbittorrent",
	"app.downloader.client.transmission|Transmission": "transmission",
	"app.downloader.client.aria2|Aria2":               "aria2",
	"app.downloader.client.pan115|Pan115":             "pan115",
	"app.downloader.client.pikpak|PikPak":             "pikpak",
	"app.indexer.client.builtin|BuiltinIndexer":       "builtin",
}

type configurationProbe struct {
	store        *config.Store
	databasePath string
	transport    http.RoundTripper
}

// Legacy type-only selectors have no record ID. Use the configured default
// when several accounts share a type, and never guess between them.
func (p configurationProbe) downloaderSettings(ctx context.Context, kind string, snapshot map[string]any) (map[string]any, error) {
	if _, err := os.Stat(p.databasePath); errors.Is(err, os.ErrNotExist) {
		return objectValue(snapshot[kind]), nil
	}
	u := url.URL{Scheme: "file", Path: p.databasePath, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var table bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='DOWNLOADER')").Scan(&table); err != nil {
		return nil, err
	}
	if !table {
		return objectValue(snapshot[kind]), nil
	}
	rows, err := tx.QueryContext(ctx, "SELECT ID,CONFIG FROM DOWNLOADER WHERE TYPE=? ORDER BY ID", kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	configs := map[string]string{}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		configs[id] = raw
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(configs) == 0 {
		return objectValue(snapshot[kind]), nil
	}
	var raw string
	if len(configs) == 1 {
		for _, v := range configs {
			raw = v
		}
	} else {
		var id string
		if err := tx.QueryRowContext(ctx, "SELECT VALUE FROM SYSTEM_DICT WHERE TYPE='SystemConfig' AND KEY='DefaultDownloader' ORDER BY ID DESC LIMIT 1").Scan(&id); err != nil {
			return nil, err
		}
		raw = configs[id]
	}
	var settings map[string]any
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return nil, err
	}
	return settings, nil
}

func plexAccountConfigured(settings map[string]any) bool {
	return text(settings["username"]) != "" && text(settings["password"]) != "" && text(settings["servername"]) != ""
}

func testMediaConnection(ctx context.Context, kind string, settings map[string]any, transport http.RoundTripper, counts bool) error {
	host, credential := text(settings["host"]), text(settings["api_key"])
	if kind == "plex" {
		credential = text(settings["token"])
		if (host == "" || credential == "") && plexAccountConfigured(settings) {
			username, server := text(settings["username"]), text(settings["servername"])
			identity := sha256.Sum256([]byte("nas-tools/config-test\000" + username + "\000" + server))
			// ResolvePlexAccount verifies the server's machine ID and access token.
			_, err := mediaserver.ResolvePlexAccount(ctx, username, text(settings["password"]), server, hex.EncodeToString(identity[:16]), false, transport)
			return err
		}
	}
	client, err := mediaserver.New(kind, host, credential, transport)
	if err != nil {
		return err
	}
	if counts && kind != "plex" {
		document, err := client.MediaCounts(ctx)
		if err == nil && len(document) == 0 {
			return mediaserver.ErrResponse
		}
		return err
	}
	return client.Check(ctx)
}

func (p configurationProbe) run(ctx context.Context, input any) bool {
	var commands []string
	switch v := input.(type) {
	case nil:
		return true
	case string:
		if v == "" {
			return true
		}
		commands = []string{v}
	case []any:
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return false
			}
			commands = append(commands, s)
		}
	default:
		return false
	}
	// Reject the entire request before contacting any configured service.
	for _, cmd := range commands {
		if connectionCommands[cmd] == "" {
			return false
		}
	}
	if len(commands) == 0 {
		return true
	}
	snapshot, err := p.store.Snapshot()
	if err != nil {
		return false
	}
	for _, cmd := range commands {
		kind := connectionCommands[cmd]
		if ctx.Err() != nil {
			return false
		}
		switch kind {
		case "builtin": // The in-process indexer has no remote login.
		case "qbittorrent", "transmission", "aria2", "pan115", "pikpak":
			settings, err := p.downloaderSettings(ctx, kind, snapshot)
			if err != nil {
				return false
			}
			_, err, _ = nativeSavedDownloaderCheck(ctx, kind, settings, p.transport)
			if err != nil {
				return false
			}
		default:
			if testMediaConnection(ctx, kind, objectValue(snapshot[kind]), p.transport, true) != nil {
				return false
			}
		}
	}
	return true
}

// A draft probe must use the credentials submitted for this host. Never
// fill missing values from the saved service or publish the draft.
func (p configurationProbe) check(ctx context.Context, fields map[string]any) bool {
	input, draft := fields["items"]
	if !draft {
		return p.run(ctx, fields["command"])
	}
	items, ok := input.(map[string]any)
	if !ok {
		return false
	}
	cmd, _ := fields["command"].(string)
	kind := connectionCommands[cmd]
	switch kind {
	case "builtin":
		return true
	case "emby", "jellyfin", "plex":
		settings := map[string]any{}
		for _, key := range []string{"host", "api_key", "token", "servername", "username", "password"} {
			if value, ok := items[kind+"."+key].(string); ok {
				settings[key] = value
			}
		}
		return testMediaConnection(ctx, kind, settings, p.transport, true) == nil
	default:
		return false
	}
}

func (p configurationProbe) handler(auth *nativeAuthentication) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims, err := auth.service.VerifyToken(r.Header.Get("Authorization"))
		if err != nil {
			writeAPIError(w, 401, 401, "登录状态无效或已过期")
			return
		}
		form := r.URL.Path == "/api/v1/config/test"
		fields := map[string]any{}
		if form {
			r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
			if r.ParseForm() != nil || !r.PostForm.Has("command") {
				writeAPIError(w, 400, 400, "缺少测试命令")
				return
			}
			fields["command"] = r.PostForm.Get("command")
		} else {
			fields, err = decodeBrushFields(r.Body)
			if err != nil {
				writeAPIError(w, 400, 400, "测试参数无效")
				return
			}
			if _, draft := fields["items"]; draft && !auth.service.IsAdministrator(claims.Username) {
				writeAPIError(w, 403, 403, "仅管理员可以测试配置草稿")
				return
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		passed := p.check(ctx, fields)
		code := 1
		if passed {
			code = 0
		}
		if form {
			writeJSON(w, 200, map[string]any{"code": code, "success": passed, "message": "", "data": map[string]any{}})
			return
		}
		writeJSON(w, 200, map[string]any{"code": code})
	}
}

func ConfigurationTestCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	p := configurationProbe{store: config.NewStore(path), databasePath: (config.Application{Path: path}).UserDatabasePath()}
	return json.NewEncoder(out).Encode(p.check(ctx, fields))
}
