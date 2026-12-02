package httpserver

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
	"github.com/0xforee/nas-tools/backend/internal/wordconfig"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

type nativeBrushRunner struct {
	path, catalog, generation string
	words                     *wordconfig.Store
	settings                  *systemconfig.Store
	auth                      *nativeAuthentication
}

// A title-only brush lookup has no verified TMDB identity or library category.
// Use the same local recognition settings as the other native release readers.
func (r *nativeBrushRunner) identify(ctx context.Context, c brushScanCandidate) (brushMediaInput, map[string]any, error) {
	processed, err := r.words.Process(ctx, c.Brush.Title)
	if err != nil {
		return brushMediaInput{}, nil, err
	}
	options, err := mediameta.ReadLabelOptions(ctx, r.settings)
	if err != nil {
		return brushMediaInput{}, nil, err
	}
	meta, err := mediameta.ParseWithOptions(ctx, processed.Title, "", options)
	if err != nil {
		return brushMediaInput{}, nil, err
	}
	info, _ := classicLocalTitle(c.Brush.Title, processed, meta)
	info["site"], info["enclosure"], info["size"] = c.SiteName, c.Brush.Enclosure, c.Brush.Size
	return brushMediaInput{Type: text(info["type"])}, info, nil
}

func classicLocalTitle(title string, processed wordconfig.ProcessResult, meta mediameta.Metadata) (map[string]any, mediameta.EpisodeInfo) {
	// Original video parsers treat a bare one-to-four digit video filename
	// as an episode, including names that otherwise resemble a release year.
	ext := filepath.Ext(processed.Title)
	number := strings.TrimSuffix(processed.Title, ext)
	if localMediaExtensions[ext] && len(number) > 0 && len(number) < 5 && strings.Trim(number, "0123456789") == "" {
		n, _ := strconv.Atoi(number)
		meta = mediameta.Metadata{Episodes: mediameta.EpisodeInfo{TV: true, Episode: &n}}
	}
	label := "电影"
	ep := meta.Episodes
	seasons := brushEpisodeList(ep.Season, ep.EndSeason)
	seasonCount := len(seasons)
	if ep.TV {
		label = "电视剧"
		if len(seasons) == 0 {
			seasons = []int{1}
		}
	}
	var cn, en []string
	lastChinese := false
	for _, token := range strings.Fields(meta.Title) {
		if strings.IndexFunc(token, unicode.IsLetter) >= 0 {
			lastChinese = strings.IndexFunc(token, func(ch rune) bool { return unicode.Is(unicode.Han, ch) }) >= 0
		}
		if lastChinese {
			cn = append(cn, token)
		} else {
			en = append(en, token)
		}
	}
	info := map[string]any{
		"id": nil, "orgid": nil, "tmdb_id": nil, "imdb_id": nil, "title": nil, "year": brushOptionalText(meta.Year),
		"type": label, "media_type": label, "vote": 0, "image": nil, "overview": "", "link": "",
		"season": seasons, "episode": brushEpisodeList(ep.Episode, ep.EndEpisode), "backdrop": "../static/img/tmdb.webp", "poster": "",
		"org_string": title, "rev_string": processed.Title, "subtitle": nil,
		"cn_name": brushOptionalText(strings.Join(cn, " ")), "en_name": brushOptionalText(cases.Title(language.Und).String(strings.Join(en, " "))),
		"total_seasons": seasonCount, "total_episodes": ep.Count, "part": brushOptionalText(meta.Part),
		"resource_type": brushOptionalText(meta.Source), "resource_effect": brushOptionalText(meta.Effect), "resource_pix": brushOptionalText(meta.Resolution),
		"resource_team": brushOptionalText(meta.Team), "customization": brushOptionalText(meta.Customization), "video_encode": brushOptionalText(meta.VideoCodec), "audio_encode": brushOptionalText(meta.AudioCodec),
		"category": "", "douban_id": 0, "keyword": nil, "original_language": nil, "original_title": nil, "release_date": nil, "networks": nil, "runtime": 0,
		"fav": "0", "rss_sites": []string{}, "search_sites": []string{}, "site": nil, "site_order": 0, "user_name": nil, "enclosure": nil,
		"res_order": 0, "filter_rule": nil, "over_edition": nil, "size": 0, "seeders": 0, "peers": 0, "page_url": nil, "upload_volume_factor": nil,
		"download_volume_factor": nil, "hit_and_run": nil, "rssid": nil, "save_path": nil, "download_setting": nil,
		"ignored_words": processed.Ignored, "replaced_words": processed.Replaced, "offset_words": processed.Offsets,
	}
	return info, ep
}

func brushOptionalText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func brushEpisodeList(first, last *int) []int {
	list := []int{}
	if first != nil {
		if last == nil {
			return []int{*first}
		}
		end := *last
		for i := *first; i <= end; i++ {
			list = append(list, i)
		}
	}
	return list
}

func brushSignal(ctx context.Context, db *sql.DB, kind, key, ref string, data map[string]any) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = bus.PublishSignal(ctx, tx, kind, key, ref, data); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *nativeBrushRunner) run(ctx context.Context, id int64, rule *string) (int, error) {
	start := brushRSSScanRequest{TaskID: id, Generation: r.generation, Schedule: rule}
	return executeBrushScan(ctx, r.path, r.catalog, start, func(s *brushFeedScan, c brushScanCandidate) (bool, error) {
		media, info, err := r.identify(ctx, c)
		if err != nil {
			slog.Warn("刷流标题识别失败", "task", id)
			return false, ctx.Err()
		}
		key, ref := rand.Text(), "brush:"+strconv.FormatInt(id, 10)
		add := map[string]any{"media_info": info, "is_paused": c.Brush.Partial, "tag": c.Tags, "download_dir": c.SavePath, "download_setting": "-2", "downloader_id": c.Brush.Downloader, "torrent_file": nil}
		if err = brushSignal(ctx, s.db, "download.add", key, ref, add); err != nil {
			return false, err
		}
		return s.submitIdentified(ctx, r.path, c, media, func(reason string) error {
			return brushSignal(ctx, s.db, "download.fail", key, ref, map[string]any{"media_info": info, "reason": reason})
		})
	})
}

func (r *nativeBrushRunner) start(ctx context.Context) func() {
	if r == nil {
		return func() {}
	}
	var workers sync.WaitGroup
	workers.Add(1)
	go func() {
		defer workers.Done()
		var active sync.Map
		slots := make(chan struct{}, 10)
		err := runBrushRSSTimer(ctx, r.path, func(o brushRSSOccurrence) error {
			if _, busy := active.LoadOrStore(o.TaskID, true); busy {
				return nil
			}
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer active.Delete(o.TaskID)
				deadline := time.UnixMilli(o.Deadline)
				timer := time.NewTimer(time.Until(deadline))
				defer timer.Stop()
				select {
				case slots <- struct{}{}:
					defer func() { <-slots }()
				case <-ctx.Done():
					return
				case <-timer.C:
					return
				}
				if ctx.Err() != nil || time.Now().After(deadline) {
					return
				}
				if _, err := r.run(ctx, o.TaskID, &o.Rule); err != nil && ctx.Err() == nil {
					slog.Warn("刷流 RSS 扫描未完成", "task", o.TaskID)
				}
			}()
			return nil
		})
		if err != nil && ctx.Err() == nil {
			slog.Error("刷流 RSS 定时器退出", "error", err)
		}
	}()
	return workers.Wait
}

func (r *nativeBrushRunner) manual(w http.ResponseWriter, req *http.Request, data json.RawMessage) {
	if !(configurationAPI{authentication: r.auth}).requireAdministrator(w, req) {
		return
	}
	var input struct{ ID json.Number }
	if json.Unmarshal(data, &input) != nil {
		writeAPIError(w, 400, 400, "刷流任务编号无效")
		return
	}
	id, err := input.ID.Int64()
	if err != nil || id <= 0 {
		writeAPIError(w, 400, 400, "刷流任务编号无效")
		return
	}
	n, err := r.run(req.Context(), id, nil)
	if err != nil {
		writeAPIError(w, 502, 502, "刷流扫描未完成，请核对任务、站点和下载器")
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "count": n})
}
