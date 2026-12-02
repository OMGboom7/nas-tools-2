package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/builtinindexer"
	"github.com/0xforee/nas-tools/backend/internal/diskusage"
	"github.com/0xforee/nas-tools/backend/internal/downloadhistory"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
)

type brushMediaInput struct {
	Type, Category string
	History        downloadhistory.Media
}

type brushDirectory struct {
	Type, Category, Label string
	SavePath              string `json:"save_path"`
	LocalPath             string `json:"container_path"`
}

func (q *brushSubmitRequest) selectDirectory(explicit string, media brushMediaInput, dirs []brushDirectory, file builtinindexer.SiteTorrent) error {
	q.Directory, q.LocalDir = explicit, explicit
	if explicit == "" {
		for _, d := range dirs {
			if d.Type != "" && d.Type != media.Type || d.Category != "" && d.Category != media.Category || d.SavePath == "" && d.Label == "" {
				continue
			}
			where := defaultString(d.LocalPath, d.SavePath)
			if where != "" && q.Brush.Size > 0 && !q.Brush.Partial {
				free, err := diskusage.Read(where)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
				if err == nil && free.AvailableBytes < float64(q.Brush.Size) {
					continue
				}
			}
			q.Directory, q.LocalDir, q.Category = d.SavePath, d.LocalPath, d.Label
			break
		}
	}
	if q.Directory == "" || len(dirs) == 0 {
		return nil
	}
	visit := filepath.Clean(q.Directory)
	for _, d := range dirs {
		if d.SavePath == "" {
			continue
		}
		rel, err := filepath.Rel(d.SavePath, visit)
		if err == nil && (rel == "." || filepath.IsLocal(rel)) {
			visit = filepath.Join(defaultString(d.LocalPath, d.SavePath), rel)
			break
		}
	}
	if explicit != "" || q.LocalDir == "" {
		q.LocalDir = visit
	}
	if len(file.Files) == 0 {
		return nil
	}
	name := defaultString(file.Folder, file.Files[0])
	if !filepath.IsLocal(filepath.FromSlash(name)) {
		return errBrushDetail
	}
	historyPath := filepath.Join(visit, filepath.FromSlash(name))
	q.SavePath = &historyPath
	return nil
}

func brushSpeed(raw any) (int, error) {
	if raw == nil || raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(text(raw)))
	if err != nil || n < 0 {
		return 0, errBrushDetail
	}
	return n, nil
}

func (s *brushFeedScan) fetchBrushTorrent(ctx context.Context, path string, source siteconfig.Site, link string) (builtinindexer.SiteTorrent, error) {
	var empty builtinindexer.SiteTorrent
	cache, err := filepath.Abs(filepath.Join(filepath.Dir(path), "temp"))
	if err != nil {
		return empty, err
	}
	q := builtinindexer.SiteTorrentRequest{URL: link, Directory: cache}
	if strings.HasPrefix(link, "magnet:") {
		return builtinindexer.FetchSiteTorrent(ctx, q, nil)
	}
	if err = os.MkdirAll(cache, 0700); err != nil {
		return empty, err
	}
	cfg, err := s.reader.config.Snapshot()
	if err != nil {
		return empty, err
	}
	app := objectValue(cfg["app"])
	q.UA = defaultString(text(app["user_agent"]), defaultSiteUserAgent)
	if builtinindexer.IsMTeamDownload(link) {
		site := siteconfig.Site{}
		if siteMatchesMTeamDownload(source, link) {
			site = source
		}
		if site.ID == 0 && !builtinindexer.IsSignedMTeamDownload(link) {
			return empty, errSiteLinkNotAllowed
		}
		ua, transport, err := s.reader.mteamSiteRequest(ctx, site, cfg, false)
		if err != nil {
			return empty, err
		}
		return builtinindexer.FetchCachedMTeam(ctx, link, site.APIKey, ua, cache, transport)
	}
	if subscriptionSiteOriginAllowed(source, link) {
		note, _, _, err := subscriptionRSSSiteNote(source)
		if err != nil {
			return empty, err
		}
		q.Cookie, q.UA = source.Cookie, defaultString(text(note["ua"]), q.UA)
		if note["proxy"] == "Y" {
			proxies := objectValue(app["proxies"])
			q.Proxies = map[string]string{"http": text(proxies["http"]), "https": text(proxies["https"])}
		}
	}
	return builtinindexer.FetchSiteTorrent(ctx, q, s.downloads.client.Transport)
}

func (s *brushFeedScan) prepareAndSubmit(ctx context.Context, path string, c brushScanCandidate, media brushMediaInput) (brushSubmitResult, error) {
	var result brushSubmitResult
	site, err := s.reader.sites.Get(ctx, c.Brush.SiteID)
	if err != nil {
		return result, err
	}
	current, err := brushScanDigest(ctx, s.db, c.Brush.TaskID)
	if err != nil || current != c.Brush.ScanDigest {
		return result, errBrushDetail
	}
	id, err := strconv.ParseInt(c.Brush.Downloader, 10, 64)
	if err != nil {
		return result, errBrushDetail
	}
	client, err := s.downloads.downloaders.Get(ctx, id)
	if err != nil || client.Enabled == 0 {
		return result, errBrushDetail
	}
	q := brushSubmitRequest{Brush: c.Brush, Rule: c.Rule, RuleSource: c.RuleSource, Media: media.History, ClientType: client.Type, Config: json.RawMessage(client.Config), Directories: json.RawMessage(client.DownloadDir)}
	if media.History != nil && (!media.History.Valid() || media.History["ENCLOSURE"] == nil || *media.History["ENCLOSURE"] != c.Brush.Enclosure) {
		return result, downloadhistory.ErrInput
	}
	var dirs []brushDirectory
	if err = json.Unmarshal(q.Directories, &dirs); err != nil {
		return result, err
	}
	q.UploadLimitKB, err = brushSpeed(c.Up)
	if err != nil {
		return result, err
	}
	q.DownloadLimitKB, err = brushSpeed(c.Down)
	if err != nil {
		return result, err
	}
	note, _, _, err := subscriptionRSSSiteNote(site)
	if err != nil {
		return result, err
	}
	q.Tags = append(q.Tags, c.Tags...)
	q.Tags = append(q.Tags, brushLabels(text(note["tags"]))...)
	file, err := s.fetchBrushTorrent(ctx, path, site, c.Brush.Enclosure)
	if err != nil {
		return result, err
	}
	q.Magnet, q.Torrent = file.Magnet, file.Content
	if err = q.selectDirectory(c.SavePath, media, dirs, file); err != nil {
		return result, err
	}
	op := "brush-whole"
	if c.Brush.Partial {
		op = "brush-fraction"
	}
	result, _, err = s.downloads.executeBrushSubmission(ctx, path, s.db, q, op)
	return result, err
}

// The transitional host supplies recognition fields and receives failure events.
// Credentials, file bytes and destination decisions stay in the Go process.
func (s *brushFeedScan) submitWithMedia(ctx context.Context, path string, c brushScanCandidate, index int, enc *json.Encoder, read func(any) error) (bool, error) {
	if err := enc.Encode(map[string]any{"op": "identify", "index": index, "candidate": c}); err != nil {
		return false, err
	}
	var reply struct {
		Index int
		Media *brushMediaInput
	}
	if err := read(&reply); err != nil {
		return false, err
	}
	if reply.Index != index {
		return false, errBrushDetail
	}
	if reply.Media == nil {
		return false, nil
	}
	return s.submitIdentified(ctx, path, c, *reply.Media, func(message string) error {
		return enc.Encode(map[string]any{"op": "failed", "index": index, "message": message})
	})
}

func (s *brushFeedScan) submitIdentified(ctx context.Context, path string, c brushScanCandidate, media brushMediaInput, failed func(string) error) (bool, error) {
	attempt, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	result, err := s.prepareAndSubmit(attempt, path, c, media)
	if err != nil {
		return false, failed(brushDownloadFailure(err))
	}
	if result.Pending {
		return false, errors.New("brush download awaiting confirmation")
	}
	return result.Task != "", nil
}

func brushDownloadFailure(err error) string {
	message := "读取种子或提交下载失败，请核对站点和下载器"
	var status builtinindexer.MTeamHTTPStatus
	if errors.As(err, &status) {
		message = "下载种子出错，状态码：" + strconv.Itoa(int(status))
	}
	return message
}
