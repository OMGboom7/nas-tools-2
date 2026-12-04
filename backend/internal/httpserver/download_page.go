package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/downloadcompletion"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/transmission"
)

type classicDownloadPage struct {
	service downloadService
	catalog mediaTitleCatalog
}

func (p classicDownloadPage) list(ctx context.Context, fields map[string]any) (progressRows, error) {
	item, id, _, err := p.service.configuredDownloader(ctx, text(fields["id"]))
	if err != nil || item.ID == 0 {
		return progressRows{}, err
	}
	// The old form treats a nonempty string as true, including "0".
	force := truthy(fields["force_list"])
	if s, ok := fields["force_list"].(string); ok {
		force = s != ""
	}
	rows, err := p.service.pollProgress(ctx, item, nil, force)
	if err != nil {
		return nil, err
	}
	cfg, err := p.catalog.service.configStore.Snapshot()
	if err != nil {
		return nil, err
	}
	recognition := mediaNameAPI{service: p.catalog.service, categories: p.catalog.categories}
	for _, r := range rows {
		name := text(r["name"])
		history, err := p.service.downloaders.TaskHistory(ctx, id, text(r["id"]))
		if err != nil {
			return nil, err
		}
		if _, ok := r["site_url"]; !ok {
			r["site_url"] = nil
		}
		r["title"], r["image"] = name, ""
		title, year, se, image := history.Title, history.Year, history.SeasonEpisode, history.Poster
		if title == "" {
			match, _ := recognition.recognize(ctx, name, "")
			if match == nil {
				continue
			}
			title, year, se = text(match.data["title"]), text(match.data["year"]), text(match.data["season_episode"])
			image = p.catalog.classicPoster(ctx, cfg, match.detail.Attributes, match.kind)
		}
		r["title"] = title + formatOptional(" (", year, ")") + " " + se
		r["image"] = image
	}
	return rows, nil
}

// Resolve legacy Transmission session IDs before applying hash-based seeding and
// file-selection checks. Keep the resolved hash for the subsequent mutation.
func (p classicDownloadPage) taskIDs(ctx context.Context, item downloaderconfig.Downloader, raw any) ([]string, error) {
	values, ok := raw.([]any)
	if ok && item.Type == "transmission" {
		// Older clients send a mixed selection when switching to numeric IDs.
		// The Transmission adapter historically restricts that form to numeric entries.
		var numeric []any
		for _, v := range values {
			s := text(v)
			if s != "" && strings.Trim(s, "0123456789") == "" {
				numeric = append(numeric, v)
			}
		}
		if len(numeric) > 0 {
			values = numeric
		}
	}
	if !ok {
		values = []any{raw}
	}
	if s, ok := raw.(string); ok && item.Type == "qbittorrent" && strings.Contains(s, "|") {
		values = nil
		for _, id := range strings.Split(s, "|") {
			values = append(values, id)
		}
	}
	if len(values) == 0 || len(values) > 1000 {
		return nil, errManualConfiguration
	}
	kind := item.Type
	if kind == "pan115" {
		kind = "transmission"
	} // Both use a 40-digit hexadecimal task hash.
	ids := make([]string, 0, len(values))
	seen := map[string]bool{}
	var client *transmission.Client
	for _, v := range values {
		var id string
		switch x := v.(type) {
		case string:
			id = strings.TrimSpace(x)
		case json.Number:
			id = x.String()
		default:
			return nil, errManualConfiguration
		}
		if !downloadcompletion.ValidID(kind, id) {
			n, err := strconv.ParseInt(id, 10, 64)
			if item.Type != "transmission" || err != nil || n < 0 {
				return nil, errManualConfiguration
			}
			if client == nil {
				client, err = p.service.profileClient(item)
				if err != nil {
					return nil, err
				}
			}
			id, err = client.HashForID(ctx, n)
			if err != nil {
				return nil, err
			}
		}
		id = strings.ToLower(id)
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	return ids, nil
}

func (p classicDownloadPage) run(ctx context.Context, command string, fields map[string]any) (int, map[string]any) {
	fail := func(status int, message string) (int, map[string]any) {
		return status, map[string]any{"code": -1, "retcode": -1, "msg": message, "message": message}
	}
	if command == "get_downloaded" {
		page := 1
		if v := text(fields["page"]); v != "" && v != "0" {
			var err error
			page, err = strconv.Atoi(v)
			if err != nil || page < 1 {
				return fail(400, "下载历史页码无效")
			}
		}
		rows, err := p.catalog.downloadedList(ctx, page)
		if err != nil {
			return fail(502, "下载历史读取失败")
		}
		return 200, map[string]any{"code": 0, "Items": rows}
	}
	if command == "get_downloading" {
		rows, err := p.list(ctx, fields)
		if err != nil {
			status, result := fail(502, "无法读取下载任务")
			result["result"] = progressRows{}
			return status, result
		}
		return 200, map[string]any{"code": 0, "result": rows}
	}
	switch command {
	case "pt_start", "pt_stop", "pt_remove":
	default:
		return fail(400, "未知下载操作")
	}
	item, _, _, err := p.service.configuredDownloader(ctx, "")
	if err != nil || item.ID == 0 || item.Enabled == 0 {
		return fail(409, "默认下载器未配置或未启用")
	}
	action := strings.TrimPrefix(command, "pt_")
	if item.Type == "pikpak" || item.Type == "pan115" && action != "remove" {
		return fail(501, "此下载器不支持这项操作")
	}
	ids, err := p.taskIDs(ctx, item, fields["id"])
	if err != nil {
		return fail(400, "无法确认下载任务编号")
	}
	applied := []string{}
	for _, id := range ids {
		handled, err := p.service.controlConfigured(ctx, item, id, action)
		if !handled || err != nil {
			status := 502
			msg := "下载器未确认本次操作，请核对任务状态"
			switch {
			case !handled || errors.Is(err, errDownloaderControlUnsupported):
				status, msg = 501, "此下载器不支持这项操作"
			case errors.Is(err, downloaderconfig.ErrSeedingPolicy), errors.Is(err, downloaderconfig.ErrQbProfilePending), errors.Is(err, downloaderconfig.ErrProfilePending), errors.Is(err, downloaderconfig.ErrFileSelectionPending):
				status, msg = 409, "保种条件或任务设置尚未满足，请核对下载器记录"
			}
			status, result := fail(status, msg)
			result["applied"] = applied
			result["id"] = id
			return status, result
		}
		applied = append(applied, id)
	}
	return 200, map[string]any{"retcode": 0, "id": fields["id"]}
}

func (p classicDownloadPage) handler(command string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if _, err := p.service.manualActor(r.Context(), r.Header.Get("Authorization")); manualSubmissionError(w, err) {
			return
		}
		fields, err := decodeBrushFields(r.Body)
		if err != nil {
			writeAPIError(w, 400, 400, "下载请求格式无效")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		status, result := p.run(ctx, command, fields)
		writeJSON(w, status, result)
	}
}

func DownloadPageCommand(ctx context.Context, path, command string, in io.Reader, out io.Writer) error {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	if command == "download_torrent" {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		return torrentBatchCommand(ctx, path, fields, out)
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	return withMediaCatalog(path, func(catalog mediaTitleCatalog) error {
		s := catalog.service
		store, err := downloaderconfig.Open(s.databasePath)
		if err != nil {
			return err
		}
		defer store.Close()
		page := classicDownloadPage{downloadService{downloaders: store, systemConfig: s.systemConfig, configStore: s.configStore, client: s.client}, catalog}
		if command != "get_downloading" && command != "get_downloaded" {
			locks, err := organization.OpenStore(s.databasePath)
			if err != nil {
				return err
			}
			defer locks.Close()
			page.service.manualGuards = &locks
		}
		_, result := page.run(ctx, command, fields)
		return json.NewEncoder(out).Encode(result)
	})
}
