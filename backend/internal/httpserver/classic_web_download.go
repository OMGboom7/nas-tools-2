package httpserver

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/0xforee/nas-tools/backend/internal/builtinindexer"
	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/downloadpaths"
	"github.com/0xforee/nas-tools/backend/internal/externalindexer"
	"github.com/0xforee/nas-tools/backend/internal/searchresults"
)

type classicWebDownloads struct {
	service     downloadService
	recognition mediaNameAPI
	path        string
}
type classicWebItem struct {
	searchresults.DownloadItem
	directory, setting, seeders string
	prepared                    *builtinindexer.SiteTorrent
	requireSite                 bool
	sourceURL                   string
}

func (a classicWebDownloads) handler(byID bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		token := r.Header.Get("Authorization")
		actor, err := a.service.manualActor(ctx, token)
		if manualSubmissionError(w, err) {
			return
		}
		_, username, _ := strings.Cut(actor, ":")
		fields, err := classicFormFields(w, r)
		if err != nil {
			writeAPIError(w, 400, 400, "下载请求格式无效")
			return
		}
		item, msg := a.readItem(ctx, fields, byID)
		code, task := -1, ""
		if msg == "" {
			task, msg = a.submit(ctx, item, username, a.service.auth.service.IsAdministrator(username), func() error {
				current, err := a.service.manualActor(ctx, token)
				if err != nil {
					return err
				}
				if current != actor {
					return errManualForbidden
				}
				return nil
			})
			if msg == "" {
				code = 0
				if !byID {
					msg = "下载成功"
				}
			} else if !byID && msg != "无法识别所选资源" {
				code = 1
			}
		}
		result := map[string]any{}
		if task != "" {
			result["task_id"] = task
		}
		if r.URL.Path != "/do" {
			writeJSON(w, 200, map[string]any{"code": code, "success": code == 0, "message": msg, "data": result})
			return
		}
		if byID {
			result["retcode"], result["retmsg"] = code, msg
		} else {
			result["code"], result["msg"] = code, msg
		}
		writeJSON(w, 200, result)
	}
}

func (a classicWebDownloads) readItem(ctx context.Context, f map[string]any, byID bool) (classicWebItem, string) {
	var item classicWebItem
	if byID {
		id, err := strconv.ParseInt(text(f["id"]), 10, 64)
		if err != nil || id <= 0 {
			return item, "搜索结果已过期，请重新搜索"
		}
		item.DownloadItem, err = searchresults.DownloadByID(ctx, a.path, id)
		if errors.Is(err, sql.ErrNoRows) {
			return item, "搜索结果已过期，请重新搜索"
		}
		if err != nil {
			return item, "读取搜索结果失败"
		}
		item.directory, item.setting = text(f["dir"]), text(f["setting"])
	} else {
		item.Title, item.Enclosure = text(f["title"]), text(f["enclosure"])
		item.Site, item.PageURL, item.Description = text(f["site"]), text(f["page_url"]), text(f["description"])
		item.seeders, item.Size = text(f["seeders"]), text(f["size"])
		item.directory, item.setting = text(f["dl_dir"]), text(f["dl_setting"])
		for key, ptr := range map[string]**float64{"uploadvolumefactor": &item.UploadFactor, "downloadvolumefactor": &item.DownloadFactor} {
			if val := text(f[key]); val != "" {
				n, err := strconv.ParseFloat(val, 64)
				if err != nil || math.IsInf(n, 0) || math.IsNaN(n) || n < 0 {
					return item, "促销因子无效"
				}
				*ptr = &n
			}
		}
	}
	if strings.TrimSpace(item.Title) == "" || !utf8.ValidString(item.Title) || len(item.Title) > 16<<10 || len(item.Description) > 64<<10 || len(item.PageURL) > 16<<10 || len(item.Enclosure) > 16<<10 {
		return item, "种子信息有误"
	}
	u, err := url.Parse(item.Enclosure)
	if err != nil || u.Fragment != "" || (u.Scheme != "magnet" || classicTorrentMagnet(item.Enclosure, true) == "") && ((u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil) {
		return item, "下载链接无效"
	}
	return item, ""
}

func (a classicWebDownloads) submit(ctx context.Context, i classicWebItem, user string, administrator bool, current func() error) (string, string) {
	s := a.service
	if s.systemConfig == nil || s.configStore == nil || s.sites == nil || s.downloaders == nil {
		return "", "下载配置不可用"
	}
	cfg, err := s.configStore.Snapshot()
	if err != nil {
		return "", "读取应用配置失败"
	}
	info, notice, history, err := a.media(ctx, i, user, cfg)
	if err != nil {
		return "", "无法识别所选资源"
	}
	key := rand.Text()
	if err = s.systemConfig.Transaction(ctx, func(tx *sql.Tx) error {
		return bus.PublishSignal(ctx, tx, "download.add", key, "WEB", map[string]any{"media_info": info, "is_paused": nil, "tag": nil, "download_dir": brushOptionalText(i.directory), "download_setting": brushOptionalText(i.setting), "downloader_id": nil, "torrent_file": nil})
	}); err != nil {
		return "", "记录下载事件失败"
	}
	fail := func(msg string) (string, string) {
		err := s.systemConfig.Transaction(ctx, func(tx *sql.Tx) error {
			return bus.EmitData(ctx, tx, "download_fail", key, "WEB", notice.Title+" 下载失败", "添加下载任务失败："+msg, map[string]any{"media_info": info, "reason": msg})
		})
		if err != nil {
			return "", msg + "，失败通知未保存"
		}
		return "", msg
	}
	dl, opts, err := s.resolveSearchSettings(ctx, i.Site, addResourceRequest{Setting: i.setting, Directory: i.directory}, &notice.Setting)
	if err != nil {
		return fail("请检查下载设置所选下载器是否有效且启用")
	}
	var rules []downloadpaths.Rule
	if dl.DownloadDir != "" && json.Unmarshal([]byte(dl.DownloadDir), &rules) != nil {
		return fail("下载目录配置无效")
	}
	if i.directory != "" && !administrator && (!downloadpaths.Map(i.directory, rules).Matched || strings.Contains("/"+strings.ReplaceAll(i.directory, `\`, "/")+"/", "/../")) {
		return fail("保存目录未配置在所选下载器中")
	}
	var sources []searchresults.Source
	link := i.Enclosure
	if i.prepared != nil {
		link = i.sourceURL
	}
	if link != "" {
		sources, err = searchresults.SourcesByEnclosure(ctx, a.path, link)
		if err != nil {
			return fail("读取来源信息失败")
		}
	}
	resource := externalindexer.Resource{Indexer: i.Site, Title: i.Title, DownloadURL: link}
	// Multiple indexers can report the same enclosure. Honor all observed minima.
	for _, src := range append(sources, i.Source) {
		if src.MinimumSeedTime != nil && (resource.MinimumSeedTime == nil || *src.MinimumSeedTime > *resource.MinimumSeedTime) {
			resource.MinimumSeedTime = src.MinimumSeedTime
		}
		if src.MinimumRatio != nil && (resource.MinimumRatio == nil || *src.MinimumRatio > *resource.MinimumRatio) {
			resource.MinimumRatio = src.MinimumRatio
		}
		if src.HitAndRun != nil && *src.HitAndRun {
			resource.HitAndRun = src.HitAndRun
		}
	}
	opts, err = s.preparePTSource(ctx, dl, resource, opts)
	if err != nil {
		return fail("该来源的做种要求未获准提交")
	}
	var payload builtinindexer.SiteTorrent
	var siteID int64
	if i.prepared != nil {
		payload = *i.prepared
	} else {
		payload, siteID, err = a.torrent(ctx, i, sources, cfg)
		if err != nil {
			return fail("获取种子失败，请检查站点和下载链接")
		}
	}
	if payload.Magnet != "" {
		if dl.Type == "qbittorrent" || dl.Type == "transmission" {
			payload.Magnet = classicTorrentMagnet(payload.Magnet, dl.Type == "qbittorrent")
		} else {
			payload.Magnet = classicAria2Magnet(payload.Magnet)
		}
		if payload.Magnet == "" {
			return fail("下载器不支持该磁力链接")
		}
	}
	q := downloadpaths.Request{Rules: rules, Directory: opts.SavePath, Type: text(info["type"]), Category: text(info["category"]), Size: i.Size, Folder: payload.Folder}
	if len(payload.Files) > 0 {
		q.FirstFile = payload.Files[0]
	}
	paths, err := downloadpaths.Select(q)
	if err != nil {
		return fail("下载目录不可用")
	}
	opts.SavePath = paths.Directory
	if dl.Type == "qbittorrent" {
		if opts.Category == "" {
			opts.Category = paths.Label
		}
		if err := classicQBIdentity(&history, payload.Magnet, payload.Content); err != nil {
			return fail("种子标识无效")
		}
	}
	if paths.History != "" {
		history.Path = &paths.History
	}
	notice.Downloader = dl.Name
	history.Title, history.Text = notice.Render()
	receipt := classicDownloadResult{history: history}
	actor := "classic:" + bus.Hash([]string{"WEB", user})
	task, handled, err := s.submitWithReceipt(ctx, actor, payload.Magnet, payload.Content, &dl, opts, i.Title, "WEB", nil, current, &receipt)
	if errors.Is(err, downloaderconfig.ErrManualPending) {
		return "", "下载回执待核对，请先查看原下载器中的任务"
	}
	if err != nil || !handled {
		return fail("提交下载失败，请检查下载器和任务设置")
	}
	if !receipt.reused && siteID > 0 && i.PageURL != "" {
		mapped := downloadpaths.Map(paths.Directory, rules)
		if mapped.Matched && mapped.Path != "" {
			job := siteSubtitleJob{Site: siteID, Page: i.PageURL, Directory: mapped.Path, Folder: payload.Folder}
			if err := job.download(ctx, s.sites, objectValue(cfg["app"]), s.client.Transport); err != nil {
				slog.Warn("站点字幕获取未完成", "site", siteID)
			}
		}
	}
	return task, ""
}
