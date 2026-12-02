package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/aria2"
	"github.com/0xforee/nas-tools/backend/internal/database"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/pan115"
	"github.com/0xforee/nas-tools/backend/internal/pikpak"
)

type progressRows []map[string]any

func progressSelection(value any) (map[string]bool, error) {
	ids := map[string]bool{}
	var values []any
	switch v := value.(type) {
	case nil:
	case string:
		for _, id := range strings.Split(v, "|") {
			values = append(values, id)
		}
	case json.Number:
		values = []any{v}
	case []any:
		values = v
	default:
		return nil, errors.New("invalid task selection")
	}
	for _, v := range values {
		switch v.(type) {
		case string, json.Number:
		default:
			return nil, errors.New("invalid task id")
		}
		if id := strings.TrimSpace(text(v)); id != "" {
			ids[strings.ToLower(id)] = true
		}
	}
	return ids, nil
}

// Decimal rounding matches Python round(value, digits), including binary floats at ties.
func roundedProgress(value float64, digits int) float64 {
	rounded, _ := strconv.ParseFloat(strconv.FormatFloat(value, 'f', digits, 64), 64)
	return rounded
}

func progressETA(seconds int64) string {
	switch {
	case seconds == 0:
		return "0.0"
	case seconds < 60:
		return strconv.FormatInt(seconds, 10) + "秒"
	case seconds < 3600:
		return strconv.FormatFloat(math.RoundToEven(float64(seconds)/60), 'f', 0, 64) + "分"
	case seconds < 86400:
		return strconv.FormatFloat(math.RoundToEven(float64(seconds)/3600), 'f', 0, 64) + "小时"
	default:
		return strconv.FormatFloat(math.RoundToEven(float64(seconds)/86400), 'f', 0, 64) + "天"
	}
}

func progressSpeed(down, up int64) string {
	return "↓" + legacyPathFileSize(down) + "B/s ↑" + legacyPathFileSize(up) + "B/s"
}

func progressCloudSize(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	s := string(raw)
	if raw[0] == '"' && json.Unmarshal(raw, &s) != nil {
		return ""
	}
	s = strings.Join(strings.Fields(s), "")
	s = strings.NewReplacer("iB", "", "ib", "", "B", "", "b", "").Replace(s)
	if n, err := strconv.ParseFloat(s, 64); err == nil && n >= 0 && !math.IsInf(n, 0) && !math.IsNaN(n) {
		return legacyByteSize(n)
	}
	if strings.ContainsAny(strings.ToUpper(s), "KMGTP") {
		return s
	}
	return s + "B"
}

func (s downloadService) pollProgress(ctx context.Context, item downloaderconfig.Downloader, ids map[string]bool, forceList bool) (progressRows, error) {
	rows := progressRows{}
	if item.Enabled == 0 {
		return rows, nil
	}
	tagged := item.OnlyNastool != 0 && !forceList
	var cfg map[string]any
	if err := json.Unmarshal([]byte(item.Config), &cfg); err != nil {
		return nil, err
	}
	switch item.Type {
	case "qbittorrent":
		c, err := s.qbProfileClient(item)
		if err != nil {
			return nil, err
		}
		tasks, err := c.ProgressTasks(ctx, slices.Sorted(maps.Keys(ids)))
		if err != nil {
			return nil, err
		}
		for _, t := range tasks {
			if len(ids) > 0 && !ids[strings.ToLower(t.Hash)] || tagged && !t.HasTag("NASTOOL") {
				continue
			}
			pct := roundedProgress(t.Progress*100, 1)
			speed, state := progressSpeed(t.DownloadSpeed, t.UploadSpeed), "Downloading"
			if t.State == "pausedDL" || t.State == "stoppedDL" {
				speed, state = "已暂停", "Stoped"
			} else if pct < 100 {
				speed += " " + progressETA(t.ETA)
			}
			rows = append(rows, map[string]any{"id": t.Hash, "name": t.Name, "progress": pct, "speed": speed, "state": state, "site_url": c.Address()})
		}
	case "transmission":
		c, err := s.profileClient(item)
		if err != nil {
			return nil, err
		}
		tasks, err := c.ProgressTasks(ctx, tagged)
		if err != nil {
			return nil, err
		}
		numeric := map[int64]bool{}
		for id := range ids {
			if n, err := strconv.ParseInt(id, 10, 64); err == nil {
				numeric[n] = true
			}
		}
		for _, t := range tasks {
			if tagged && !slices.Contains(t.Labels, "NASTOOL") {
				continue
			}
			if len(numeric) > 0 && !numeric[t.ID] || len(numeric) == 0 && len(ids) > 0 && !ids[strings.ToLower(t.Hash)] {
				continue
			}
			rows = append(rows, map[string]any{"id": t.Hash, "name": t.Name, "progress": math.RoundToEven(t.Progress * 100), "speed": progressSpeed(t.DownloadSpeed, t.UploadSpeed), "state": "Downloading", "site_url": c.Address()})
		}
	case "aria2":
		c, err := aria2.NewClassic(text(cfg["host"]), text(cfg["port"]), text(cfg["secret"]), s.client.Transport)
		if err != nil {
			return nil, err
		}
		tasks, err := c.ProgressTasks(ctx)
		if err != nil {
			return nil, err
		}
		for _, t := range tasks {
			speed, state := progressSpeed(t.DownloadSpeed, t.UploadSpeed), "Downloading"
			if t.Status == "paused" {
				speed, state = "已暂停", "Stoped"
			}
			rows = append(rows, map[string]any{"id": t.GID, "name": t.TorrentName, "progress": roundedProgress(t.Progress, 1) * 100, "speed": speed, "state": state})
		}
	case "pan115":
		c, err := pan115.New(text(cfg["cookie"]), s.client.Transport)
		if err != nil {
			return nil, err
		}
		tasks, err := c.Tasks(ctx)
		if err != nil {
			return nil, err
		}
		for _, t := range tasks {
			rows = append(rows, map[string]any{"id": t.Hash, "name": t.Name, "progress": roundedProgress(t.Progress, 1), "speed": "↓" + progressCloudSize(t.Peers) + "B/s ↑" + progressCloudSize(t.RateDownload) + "B/s", "state": "Downloading"})
		}
	case "pikpak":
		c, err := pikpak.New(text(cfg["username"]), text(cfg["password"]), text(cfg["proxy"]), s.client.Transport)
		if err != nil {
			return nil, err
		}
		tasks, err := c.Tasks(ctx)
		if err != nil {
			return nil, err
		}
		for _, t := range tasks {
			rows = append(rows, map[string]any{"id": t.ID, "file_id": t.FileID, "name": t.Name, "nomenu": true, "noprogress": true})
		}
	default:
		return nil, errors.New("unknown downloader")
	}
	return rows, nil
}

func (s downloadService) serveProgress(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil || s.downloaders == nil {
		writeAPIError(w, 503, 503, "下载器配置不可用")
		return
	}
	if _, err := s.auth.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
		writeAPIError(w, 401, 401, "invalid authorization")
		return
	}
	var selection any
	command := r.URL.Path == "/do"
	if command {
		fields, err := decodeBrushFields(r.Body)
		if err != nil {
			writeAPIError(w, 400, 400, "下载任务参数无效")
			return
		}
		selection = fields["ids"]
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		if err := r.ParseForm(); err != nil || !r.PostForm.Has("ids") {
			writeAPIError(w, 400, 400, "缺少下载任务参数")
			return
		}
		selection = r.PostForm.Get("ids")
	}
	ids, err := progressSelection(selection)
	if err != nil {
		writeAPIError(w, 400, 400, "下载任务参数无效")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	item, _, _, err := s.configuredDownloader(ctx, "")
	rows := progressRows{}
	if err == nil {
		rows, err = s.pollProgress(ctx, item, ids, false)
	}
	// The original poller treats an unavailable downloader as an empty list and retries.
	if err != nil {
		rows = progressRows{}
	}
	if command {
		writeJSON(w, 200, map[string]any{"retcode": 0, "torrents": rows})
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "message": "", "data": map[string]any{"torrents": rows}})
}

func DownloadProgressCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	ids, err := progressSelection(fields["ids"])
	if err != nil {
		return err
	}
	id, err := strconv.ParseInt(text(fields["downloader_id"]), 10, 64)
	if err != nil || id <= 0 {
		return errors.New("invalid downloader id")
	}
	item, err := database.ReadProgressDownloader(ctx, path, id)
	if err != nil {
		return err
	}
	force, _ := fields["force_list"].(bool)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rows, err := (downloadService{client: http.DefaultClient}).pollProgress(ctx, item, ids, force)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(rows)
}
