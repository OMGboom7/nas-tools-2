package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/transferhistory"
)

type transferNoticeAttachment struct {
	Thumb, Backdrop, Poster, ArtID, Kind, Link string
}

func (a transferNoticeAttachment) image(ctx context.Context, service notificationService, channel string) string {
	if a.Kind == "" {
		return ""
	}
	switch channel {
	case "slack", "telegram", "wechat", "synologychat", "webhook":
	default:
		return ""
	}
	if a.Thumb != "" {
		return a.Thumb
	}
	if a.ArtID != "" && service.config != nil {
		images, err := lookupFanartImages(ctx, service.config, a.Kind, a.ArtID, service.client.Transport)
		if err == nil && images.Images["thumb"] != "" {
			return images.Images["thumb"]
		}
	}
	if a.Backdrop != "" {
		return a.Backdrop
	}
	if a.Poster != "" {
		return a.Poster
	}
	return "https://s3.bmp.ovh/imgs/2022/07/10/77ef9500c851935b.webp"
}

type classicTransferMedia struct {
	Title, Type, Season, SeasonEpisode, Vote, Category, Quality, Team, Custom, Source string
	Simple, Categorized                                                               bool
	Size                                                                              int64
	Total, Existing                                                                   int
	First, Last                                                                       *int
	Art                                                                               transferNoticeAttachment
}

func (m classicTransferMedia) render() (string, string) {
	movie := m.Type == "电影"
	title := m.Title
	if !movie {
		if m.Total == 1 {
			title += " " + m.SeasonEpisode
		} else {
			title += fmt.Sprintf(" %s 共%d集", m.Season, m.Total)
		}
	}
	title += " 已入库"
	size := legacyPathFileSize(m.Size)
	var parts []string
	team := strings.TrimSpace(m.Team) != ""
	if m.Simple {
		var tags []string
		if strings.TrimSpace(m.Custom) != "" {
			tags = append(tags, m.Custom)
		}
		if team {
			tags = append(tags, m.Team)
		}
		if len(tags) > 0 {
			parts = append(parts, strings.Join(tags, "."))
		}
		parts = append(parts, size)
		if strings.TrimSpace(m.Quality) != "" {
			parts = append(parts, m.Quality)
		}
		if m.Category != "" {
			if movie && m.Categorized {
				parts = append(parts, "类型："+m.Category)
			}
			if !movie {
				parts = append(parts, "类型："+m.Type, m.Category)
			}
		}
	} else {
		if m.Vote != "" {
			parts = append(parts, m.Vote)
		}
		parts = append(parts, "类型："+m.Type)
		if m.Category != "" && (!movie || m.Categorized) {
			parts = append(parts, "类别："+m.Category)
		}
		if strings.TrimSpace(m.Quality) != "" || movie && m.Quality != "" {
			parts = append(parts, "质量："+m.Quality)
		}
		if team {
			parts = append(parts, "发布组/字幕组："+m.Team)
		}
		label := "大小："
		if !movie && m.Total != 1 {
			label = "总大小："
		}
		parts = append(parts, label+size, "来自："+m.Source)
	}
	if movie && m.Existing != 0 {
		parts = append(parts, fmt.Sprintf("%d个文件已存在", m.Existing))
	}
	return title, strings.Join(parts, "，")
}

// The classic organizer compares each file's episodes with the first file in
// that title and season. Its first item's description and artwork survive aggregation.
func (m classicTransferMedia) covers(other classicTransferMedia) bool {
	if other.First == nil {
		return true
	}
	if m.First == nil {
		return false
	}
	last := func(n classicTransferMedia) int {
		if n.Last != nil {
			return *n.Last
		}
		return *n.First
	}
	return *m.First <= *other.First && last(m) >= last(other)
}

type classicTransferRequest struct {
	Run          string
	Item         int
	History      *transferhistory.RecordInput
	Media        *classicTransferMedia
	Path, Reason string
	Count        int
}

func emitTransferNotice(ctx context.Context, tx *sql.Tx, ref, kind, title, body string, art transferNoticeAttachment) error {
	return bus.EmitData(ctx, tx, kind, ref, ref, title, body, map[string]any{"classic_notice": art})
}

func emitSeriesNotices(ctx context.Context, tx *sql.Tx, run, link string) error {
	rows, err := tx.QueryContext(ctx, "SELECT ITEM,MEDIA FROM GO_CLASSIC_TRANSFER_NOTICES WHERE RUN=? AND MEDIA IS NOT NULL ORDER BY ITEM", run)
	if err != nil {
		return err
	}
	defer rows.Close()
	type group struct {
		first int
		media classicTransferMedia
	}
	var groups []group
	keys := map[[2]string]int{}
	for rows.Next() {
		var item int
		var raw string
		var m classicTransferMedia
		if err := rows.Scan(&item, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return err
		}
		key := [2]string{m.Title, m.Season}
		i, found := keys[key]
		if !found {
			keys[key] = len(groups)
			groups = append(groups, group{item, m})
			continue
		}
		first := &groups[i].media
		if !first.covers(m) {
			if m.Size > math.MaxInt64-first.Size || m.Total > math.MaxInt-first.Total {
				return bus.ErrState
			}
			first.Size += m.Size
			first.Total += m.Total
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, g := range groups {
		title, body := g.media.render()
		g.media.Art.Link = link
		ref := fmt.Sprintf("classic-transfer:%s:series:%d", run, g.first)
		if err := emitTransferNotice(ctx, tx, ref, "transfer_finished", title, body, g.media.Art); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, "UPDATE GO_CLASSIC_TRANSFER_NOTICES SET MEDIA=NULL WHERE RUN=? AND MEDIA IS NOT NULL", run)
	return err
}

func commitClassicTransfer(ctx context.Context, tx *sql.Tx, q classicTransferRequest, op, link string) error {
	if len(q.Run) != 32 || strings.Trim(q.Run, "0123456789abcdef") != "" {
		return bus.ErrState
	}
	item := q.Item
	var staged any
	switch op {
	case "item":
		m, h := q.Media, q.History
		if item <= 0 || m == nil || h == nil || m.Title == "" || h.Target == "" || m.Source != h.Source || m.Type != h.Type || m.Type == "" || m.Size < 0 || m.Total < 0 {
			return bus.ErrState
		}
		if m.Type != "电影" {
			raw, err := json.Marshal(m)
			if err != nil {
				return err
			}
			staged = string(raw)
		}
	case "summary", "abandon":
		item = 0
	case "failure":
		if q.Path == "" || q.Count <= 0 {
			return bus.ErrState
		}
		item = -1
	default:
		return bus.ErrState
	}
	if _, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS GO_CLASSIC_TRANSFER_NOTICES(RUN TEXT NOT NULL,ITEM INTEGER NOT NULL,DIGEST TEXT NOT NULL,MEDIA TEXT,PRIMARY KEY(RUN,ITEM))"); err != nil {
		return err
	}
	digest := bus.Hash([]any{op, q})
	var saved string
	err := tx.QueryRowContext(ctx, "SELECT DIGEST FROM GO_CLASSIC_TRANSFER_NOTICES WHERE RUN=? AND ITEM=?", q.Run, item).Scan(&saved)
	if err == nil {
		if digest != saved {
			return bus.ErrState
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if item > 0 {
		var closed bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM GO_CLASSIC_TRANSFER_NOTICES WHERE RUN=? AND ITEM<=0)", q.Run).Scan(&closed); err != nil {
			return err
		}
		if closed {
			return bus.ErrState
		}
	}
	result, err := tx.ExecContext(ctx, "INSERT INTO GO_CLASSIC_TRANSFER_NOTICES(RUN,ITEM,DIGEST,MEDIA) VALUES(?,?,?,?)", q.Run, item, digest, staged)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return bus.ErrState
	}
	ref := "classic-transfer:" + q.Run + ":" + strconv.Itoa(item)
	switch op {
	case "abandon":
		_, err := tx.ExecContext(ctx, "UPDATE GO_CLASSIC_TRANSFER_NOTICES SET MEDIA=NULL WHERE RUN=? AND MEDIA IS NOT NULL", q.Run)
		return err
	case "summary":
		return emitSeriesNotices(ctx, tx, q.Run, link)
	case "failure":
		return emitTransferNotice(ctx, tx, ref, "transfer_fail", fmt.Sprintf("【%d 个文件入库失败】", q.Count), "源路径："+q.Path+"\n原因："+q.Reason, transferNoticeAttachment{Link: link})
	default:
		if err := transferhistory.RecordTx(ctx, tx, *q.History); err != nil {
			return err
		}
		if q.Media.Type != "电影" {
			return nil
		}
		title, body := q.Media.render()
		art := q.Media.Art
		art.Link = link
		return emitTransferNotice(ctx, tx, ref, "transfer_finished", title, body, art)
	}
}

func ClassicTransferCommand(ctx context.Context, path, op string, in io.Reader, out io.Writer) error {
	input := &io.LimitedReader{R: in, N: 8 << 20}
	d := json.NewDecoder(input)
	d.DisallowUnknownFields()
	var q classicTransferRequest
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || input.N == 0 {
		return bus.ErrState
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	dbPath := (config.Application{Path: path}).UserDatabasePath()
	u := url.URL{Scheme: "file", Path: dbPath, RawQuery: "mode=rw&_pragma=busy_timeout(5000)&_txlock=immediate"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	page := "history"
	if op == "failure" {
		page = "unidentification"
	}
	link := classicPageLink(path, page)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := commitClassicTransfer(ctx, tx, q, op, link); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	deferred := false
	if op != "item" || q.Media.Type == "电影" {
		deferred = deliverScopedNoticePages(ctx, path, dbPath, (*bus.Store).PendingClassicTransfers, true) != nil
	}
	return json.NewEncoder(out).Encode(map[string]bool{"deliveryDeferred": deferred})
}
