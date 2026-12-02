package httpserver

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
)

const brushScanSchema = `CREATE TABLE IF NOT EXISTS GO_BRUSH_SCAN_SKIP(task INTEGER NOT NULL, scope TEXT NOT NULL, article TEXT NOT NULL, PRIMARY KEY(task,scope,article));
CREATE TRIGGER IF NOT EXISTS go_brush_skip_task_deleted AFTER DELETE ON SITE_BRUSH_TASK BEGIN DELETE FROM GO_BRUSH_SCAN_SKIP WHERE task=OLD.ID; END;`

type brushScanTask struct {
	ID, SiteID                                                         int64
	Downloader, Feed, Rules, Fraction, Name, Label, SavePath, Transfer string
}

func readBrushScanTask(ctx context.Context, db brushBudgetReader, id int64) (t brushScanTask, err error) {
	err = db.QueryRowContext(ctx, `SELECT t.ID,s.ID,t.DOWNLOADER,COALESCE(NULLIF(t.RSSURL,''),s.RSSURL,''),COALESCE(t.RSS_RULE,''),
	COALESCE(t.FRACTION_RULE,''),COALESCE(t.NAME,''),COALESCE(t.LABEL,''),COALESCE(t.SAVEPATH,''),COALESCE(t.TRANSFER,'')
	FROM SITE_BRUSH_TASK t JOIN CONFIG_SITE s ON s.ID=t.SITE WHERE t.ID=? AND t.STATE='Y' AND instr(s.INCLUDE,'S')>0`, id).
		Scan(&t.ID, &t.SiteID, &t.Downloader, &t.Feed, &t.Rules, &t.Fraction, &t.Name, &t.Label, &t.SavePath, &t.Transfer)
	return
}

// A candidate can spend time resolving its torrent or its media before it is
// reserved. Recheck its settings inside the reservation transaction.
func brushScanDigest(ctx context.Context, db brushBudgetReader, taskID int64) (string, error) {
	task, err := readBrushScanTask(ctx, db, taskID)
	if err != nil {
		return "", err
	}
	site, err := siteconfig.GetIn(ctx, db, task.SiteID)
	if err != nil {
		return "", err
	}
	return bus.Hash([]any{task, site}), nil
}

func brushPublished(raw string) *time.Time {
	raw = strings.TrimSpace(raw)
	if t, err := mail.ParseDate(raw); err == nil {
		return &t
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05 -0700", "2006-01-02 15:04:05Z07:00", time.DateTime, "2006-01-02T15:04:05", time.DateOnly} {
		if t, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
			return &t
		}
	}
	return nil
}

type brushScanCandidate struct {
	Brush                          brushDownloadRequest
	Rule                           brushFractionRule
	RuleSource, SiteName, SavePath string
	Tags                           []string
	Up, Down                       any
}

func (t brushScanTask) candidate(site, digest string, article siteFeedArticle, attr brushAttributes, rules map[string]any, fraction brushFractionRule) brushScanCandidate {
	var tags []string
	if t.Label != "" {
		tags = strings.Split(t.Label, ",")
	}
	if t.Transfer != "Y" {
		tags = append(tags, "已整理")
	}
	return brushScanCandidate{Brush: brushDownloadRequest{ScanDigest: digest, TaskID: t.ID, SiteID: t.SiteID, Downloader: t.Downloader, FeedURL: t.Feed, RuleSource: t.Rules,
		Title: article.Title, Enclosure: article.Enclosure, Size: article.Size, Deadline: attr.Deadline, Partial: fraction != (brushFractionRule{})},
		Rule: fraction, RuleSource: t.Fraction, SiteName: site, SavePath: t.SavePath, Tags: tags, Up: rules["upspeed"], Down: rules["downspeed"]}
}

type brushFeedScan struct {
	db          *sql.DB
	reader      siteBrowser
	downloads   downloadService
	catalog     rssDetailCatalog
	catalogPath string
}

// The caller resolves torrent content and media for a single candidate at a time.
// Wait for its result before spending site allowance or downloading the next one.
func (s *brushFeedScan) run(ctx context.Context, taskID int64, generation string, submit func(brushScanCandidate) (bool, error)) (int, error) {
	task, err := readBrushScanTask(ctx, s.db, taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	site, err := s.reader.sites.Get(ctx, task.SiteID)
	if err != nil {
		return 0, err
	}
	if site.Cookie == "" || site.RSSURL == "" || task.Feed == "" {
		return 0, errBrushDetail
	}
	note, _, _, err := subscriptionRSSSiteNote(site)
	if err != nil {
		return 0, err
	}
	rules, err := brushRuleFields(task.Rules)
	if err != nil {
		return 0, err
	}
	fields, err := brushRuleFields(task.Fraction)
	if err != nil {
		return 0, err
	}
	var fraction brushFractionRule
	if len(fields) > 0 {
		raw, err := json.Marshal(fields)
		if err != nil {
			return 0, err
		}
		if err = decodeFuzzyDocument(string(raw), &fraction, 64<<10); err != nil {
			return 0, err
		}
	}
	clientID, err := strconv.ParseInt(task.Downloader, 10, 64)
	if err != nil {
		return 0, err
	}
	client, err := s.downloads.downloaders.Get(ctx, clientID)
	if err != nil || client.Enabled == 0 {
		return 0, errBrushDetail
	}
	slots := func() (int64, error) {
		var n int64
		_, err := s.downloads.brushAdmission(ctx, s.db, task.ID, 0, false, client, &n)
		return n, err
	}
	limit, err := slots()
	if err != nil || limit == 0 {
		return 0, err
	}
	cfg, err := s.reader.config.Snapshot()
	if err != nil {
		return 0, err
	}
	articles, err := fetchSiteFeed(ctx, task.Feed, note["proxy"] == "Y", objectValue(cfg["app"]))
	if err != nil {
		return 0, err
	}
	digest := bus.Hash([]any{task, site})
	scope := bus.Hash([]string{generation, digest})
	if _, err = s.db.ExecContext(ctx, "DELETE FROM GO_BRUSH_SCAN_SKIP WHERE task=? AND scope<>?", task.ID, scope); err != nil {
		return 0, err
	}
	count := 0
	visited := map[string]bool{}
	// Do not continue on old settings after a feed request, detail lookup or submission.
	verify := func() error {
		current, err := brushScanDigest(ctx, s.db, task.ID)
		if err != nil || current != digest {
			return errBrushDetail
		}
		return nil
	}
	for _, article := range articles {
		if visited[article.Enclosure] {
			continue
		}
		visited[article.Enclosure] = true
		if err = verify(); err != nil {
			return count, err
		}
		key := bus.Hash(article.Enclosure)
		var skip bool
		err = s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM GO_BRUSH_SCAN_SKIP WHERE task=? AND scope=? AND article=?)", task.ID, scope, key).Scan(&skip)
		if err != nil {
			return count, err
		}
		if skip {
			continue
		}
		q := brushDetailRequest{TaskID: task.ID, SiteID: task.SiteID, FeedURL: task.Feed, Title: defaultString(article.DetailTitle, article.Title), Enclosure: article.Enclosure,
			Selection: &brushSelection{Rules: rules, Title: article.Title, Size: article.Size, Published: brushPublished(article.PubDate)}}
		if article.Link != nil {
			q.PageURL = *article.Link
		}
		attr, err := q.evaluate(ctx, s.db, s.reader, &s.catalog, s.catalogPath)
		if err != nil {
			if ctx.Err() != nil {
				return count, ctx.Err()
			}
			continue
		}
		if attr.Decision == "skip" {
			_, err = s.db.ExecContext(ctx, "INSERT OR IGNORE INTO GO_BRUSH_SCAN_SKIP(task,scope,article) VALUES(?,?,?)", task.ID, scope, key)
			if err != nil {
				return count, err
			}
		}
		if attr.Decision != "match" {
			continue
		}
		if err = verify(); err != nil {
			return count, err
		}
		delay, err := s.reader.sites.AdmitRequest(ctx, site.ID, time.Now)
		if err != nil || delay != 0 {
			continue
		}
		accepted, err := submit(task.candidate(site.Name, digest, article, attr, rules, fraction))
		if err != nil {
			return count, err
		}
		if !accepted {
			continue
		}
		count++
		if limit > 0 && int64(count) >= limit {
			break
		}
		if current, err := slots(); err != nil || current == 0 {
			return count, err
		}
	}
	return count, nil
}

type brushRSSScanRequest struct {
	TaskID     int64
	Generation string
	Prepare    bool
	Schedule   *string
}

func BrushScanCommand(ctx context.Context, path, catalogPath string, in io.Reader, out io.Writer) error {
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 4096), 2<<20)
	read := func(dst any) error {
		if !lines.Scan() {
			return io.ErrUnexpectedEOF
		}
		return decodeFuzzyDocument(lines.Text(), dst, 2<<20)
	}
	var start brushRSSScanRequest
	if err := read(&start); err != nil {
		return err
	}
	if _, err := hex.DecodeString(start.Generation); err != nil || len(start.Generation) != 32 || start.TaskID <= 0 {
		return errBrushDetail
	}
	index := 0
	enc := json.NewEncoder(out)
	count, err := executeBrushScan(ctx, path, catalogPath, start, func(scan *brushFeedScan, candidate brushScanCandidate) (bool, error) {
		index++
		if start.Prepare {
			return scan.submitWithMedia(ctx, path, candidate, index, enc, read)
		}
		if err := enc.Encode(map[string]any{"op": "submit", "index": index, "candidate": candidate}); err != nil {
			return false, err
		}
		var ack struct {
			Index    int
			Accepted *bool
		}
		if err := read(&ack); err != nil {
			return false, err
		}
		if ack.Index != index || ack.Accepted == nil {
			return false, errBrushDetail
		}
		return *ack.Accepted, nil
	})
	if errors.Is(err, errExpiredSiteFeed) {
		return enc.Encode(map[string]any{"op": "expired"})
	}
	if err != nil {
		return err
	}
	return enc.Encode(map[string]any{"op": "done", "count": count})
}

func executeBrushScan(ctx context.Context, path, catalogPath string, start brushRSSScanRequest, submit func(*brushFeedScan, brushScanCandidate) (bool, error)) (int, error) {
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return 0, err
	}
	defer release()
	dbPath := (config.Application{Path: path}).UserDatabasePath()
	if organization.CopySupported {
		locks, err := organization.OpenJobLocks(dbPath)
		if err != nil {
			return 0, err
		}
		guard, err := locks.AcquireJob(ctx, "brush-rss:"+strconv.FormatInt(start.TaskID, 10))
		if err != nil {
			return 0, err
		}
		defer guard.Close()
	}
	db, err := (subscriptionService{databasePath: dbPath}).openNativeSubscriptionWriteDatabase()
	if err != nil {
		return 0, err
	}
	defer db.Close()
	if start.Schedule != nil {
		var current bool
		err = db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM SITE_BRUSH_TASK WHERE ID=? AND STATE='Y' AND INTEVAL=?)", start.TaskID, *start.Schedule).Scan(&current)
		if err != nil {
			return 0, err
		}
		if !current {
			return 0, nil
		}
	}
	if _, err = db.ExecContext(ctx, brushReceiptSchema+brushFractionSchema+brushRevisionSchema+brushScanSchema); err != nil {
		return 0, err
	}
	if _, err = reconcileBrushReceipts(ctx, db, dbPath, start.TaskID); err != nil {
		return 0, err
	}
	sites, err := siteconfig.Open(dbPath)
	if err != nil {
		return 0, err
	}
	defer sites.Close()
	clients, err := downloaderconfig.Open(dbPath)
	if err != nil {
		return 0, err
	}
	defer clients.Close()
	scan := brushFeedScan{db: db, reader: brushSiteReader(path, sites), catalogPath: catalogPath, downloads: downloadService{client: http.DefaultClient, downloaders: clients}}
	return scan.run(ctx, start.TaskID, start.Generation, func(c brushScanCandidate) (bool, error) { return submit(&scan, c) })
}
