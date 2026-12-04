package httpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/auth"
	"github.com/0xforee/nas-tools/backend/internal/browserruntime"
	"github.com/0xforee/nas-tools/backend/internal/builtinindexer"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
	"github.com/0xforee/nas-tools/backend/internal/torrentmeta"
)

func (a classicWebDownloads) batchHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	token := r.Header.Get("Authorization")
	actor, err := a.service.manualActor(ctx, token)
	if manualSubmissionError(w, err) {
		return
	}
	fields, err := decodeBrushFields(r.Body)
	if err != nil {
		writeAPIError(w, 400, 400, "下载请求格式无效")
		return
	}
	_, username, _ := strings.Cut(actor, ":")
	result := a.batch(ctx, fields, actor, a.service.auth.service.IsAdministrator(username), func() error {
		current, err := a.service.manualActor(ctx, token)
		if err != nil {
			return err
		}
		if current != actor {
			return errManualForbidden
		}
		return nil
	})
	writeJSON(w, 200, result)
}

func (a classicWebDownloads) batch(ctx context.Context, fields map[string]any, actor string, admin bool, current func() error) map[string]any {
	tasks := []string{}
	fail := func(msg string) map[string]any { return map[string]any{"code": -1, "msg": msg, "tasks": tasks} }
	files, ok := fields["files"].([]any)
	if !ok && fields["files"] != nil {
		return fail("种子文件列表无效")
	}
	urls, ok := fields["urls"].([]any)
	if s, okString := fields["urls"].(string); okString {
		urls = []any{s}
	} else if !ok && fields["urls"] != nil {
		return fail("站点链接列表无效")
	}
	if len(files)+len(urls) > 128 {
		return fail("每批最多提交 128 项")
	}
	_, username, _ := strings.Cut(actor, ":")
	item := classicWebItem{directory: text(fields["dl_dir"]), setting: text(fields["dl_setting"])}
	item.Site = "WEB"
	submit := func(name string, p builtinindexer.SiteTorrent) string {
		item.Title, item.prepared = name, &p
		id, msg := a.submit(ctx, item, username, admin, current)
		if msg == "" {
			tasks = append(tasks, id)
		}
		return msg
	}
	for _, raw := range files {
		if raw == nil {
			continue
		}
		upload := objectValue(objectValue(raw)["upload"])
		name := text(upload["filename"])
		data, err := stagedTorrent(ctx, a.path, actor, name, text(upload["digest"]))
		if err != nil {
			return fail("请核对文件名并重新上传种子文件")
		}
		folder, files, err := torrentmeta.DownloadLayout(data)
		if err != nil {
			return fail("无法读取种子文件")
		}
		if msg := submit(name, builtinindexer.SiteTorrent{Content: data, Folder: folder, Files: files}); msg != "" {
			return fail(msg)
		}
	}
	for _, raw := range urls {
		link, ok := raw.(string)
		if !ok {
			return fail("站点链接无效")
		}
		link = strings.TrimSpace(link)
		if link == "" {
			continue
		}
		u, err := url.Parse(link)
		if err != nil || len(link) > 16<<10 || u.User != nil || u.Fragment != "" || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fail("站点链接无效")
		}
		if err := current(); err != nil {
			return fail("下载权限已变更")
		}
		cfg, err := a.service.configStore.Snapshot()
		if err != nil {
			return fail("无法读取站点配置")
		}
		item.Enclosure, item.requireSite, item.prepared = link, true, nil
		p, _, err := a.torrent(ctx, item, nil, cfg)
		if err != nil || len(p.Content) == 0 {
			return fail("无法从已配置站点获取种子文件")
		}
		name := p.Filename
		if name == "" {
			meta, err := torrentmeta.Parse(p.Content)
			if err != nil {
				return fail("种子文件无效")
			}
			name = meta.Name
		}
		item.Enclosure, item.sourceURL = "", link
		if msg := submit(name, p); msg != "" {
			return fail(msg)
		}
	}
	if len(tasks) == 0 {
		return fail("没有种子文件或者种子链接")
	}
	return map[string]any{"code": 0, "msg": "添加下载完成！", "tasks": tasks}
}

// Flask has authenticated the caller. Resolve the account from the current
// native database, including again immediately before a remote submission.
func torrentAccount(ctx context.Context, path, username string) (string, bool, error) {
	cfg, err := config.NewStore(path).Snapshot()
	if err != nil {
		return "", false, err
	}
	if username == "" {
		return "", false, errManualUnauthorized
	}
	if text(objectValue(cfg["app"])["login_user"]) == username {
		return "0:" + username, true, nil
	}
	store, err := auth.OpenSQLiteUserStore((config.Application{Path: path}).UserDatabasePath())
	if err != nil {
		return "", false, err
	}
	defer store.Close()
	user, err := store.FindByName(ctx, username)
	if err != nil || !slices.Contains(user.Permissions, "下载管理") {
		return "", false, errManualForbidden
	}
	return strconv.FormatInt(user.ID, 10) + ":" + user.Name, false, nil
}

func TorrentUploadCommand(ctx context.Context, path, username, name string, in io.Reader, out io.Writer) error {
	actor, _, err := torrentAccount(ctx, path, username)
	if err != nil {
		return err
	}
	digest, err := stageTorrent(ctx, path, actor, name, in)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]any{"code": 0, "digest": digest, "filename": name})
}

func torrentBatchCommand(ctx context.Context, path string, fields map[string]any, out io.Writer) error {
	username := text(fields["username"])
	actor, admin, err := torrentAccount(ctx, path, username)
	if err != nil {
		return err
	}
	return withMediaCatalog(path, func(c mediaTitleCatalog) error {
		s := c.service
		dl, err := downloaderconfig.Open(s.databasePath)
		if err != nil {
			return err
		}
		defer dl.Close()
		sites, err := siteconfig.Open(s.databasePath)
		if err != nil {
			return err
		}
		defer sites.Close()
		guards, err := organization.OpenStore(s.databasePath)
		if err != nil {
			return err
		}
		defer guards.Close()
		runtime, err := config.FromEnv()
		if err != nil {
			return err
		}
		service := downloadService{configStore: s.configStore, systemConfig: s.systemConfig, client: s.client, downloaders: dl, sites: sites, siteLimits: &siteRequestLimiter{}, manualGuards: &guards, browser: browserruntime.New(runtime.BrowserBinary)}
		api := classicWebDownloads{service, mediaNameAPI{service: s, categories: c.categories}, path}
		result := api.batch(ctx, objectValue(fields["input"]), actor, admin, func() error {
			now, _, err := torrentAccount(ctx, path, username)
			if err != nil {
				return err
			}
			if now != actor {
				return errManualForbidden
			}
			return nil
		})
		return json.NewEncoder(out).Encode(result)
	})
}
