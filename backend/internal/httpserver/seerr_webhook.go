package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/bus"
)

// Jellyseerr and Overseerr use the original API key and can redeliver an
// approval, including a season created by an earlier approval.
func (s subscriptionService) serveSeerrApproval(w http.ResponseWriter, r *http.Request) {
	if s.configStore == nil || s.systemConfig == nil {
		http.Error(w, "订阅服务不可用", http.StatusServiceUnavailable)
		return
	}
	cfg, err := s.configStore.Snapshot()
	if err != nil {
		http.Error(w, "配置不可用", 503)
		return
	}
	if !requireConfiguredAPIKey(w, r, cfg) {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	var envelope struct {
		Type string `json:"notification_type"`
	}
	if err != nil || json.Unmarshal(raw, &envelope) != nil || envelope.Type == "" {
		http.Error(w, "非法请求！", http.StatusBadRequest)
		return
	}
	if envelope.Type != "MEDIA_APPROVED" && envelope.Type != "MEDIA_AUTO_APPROVED" {
		io.WriteString(w, "ok")
		return
	}
	var payload struct {
		Subject string `json:"subject"`
		Media   struct {
			Type string      `json:"media_type"`
			ID   json.Number `json:"tmdbId"`
		} `json:"media"`
		Request struct {
			Name string `json:"requestedBy_username"`
		} `json:"request"`
		Extra []struct {
			Name  string          `json:"name"`
			Value json.RawMessage `json:"value"`
		} `json:"extra"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || !numericTMDBID(payload.Media.ID.String()) || strings.TrimSpace(payload.Subject) == "" {
		http.Error(w, "请求参数不正确！", http.StatusBadRequest)
		return
	}
	input := subscriptionUpsertRequest{Name: payload.Subject, MediaID: payload.Media.ID.String(), approval: &seerrApproval{requester: payload.Request.Name, domain: text(objectValue(cfg["app"])["domain"])}}
	seasons := []string{""}
	switch payload.Media.Type {
	case "movie":
		input.Type = "MOV"
	case "tv":
		input.Type = "TV"
		seasons = nil
		for _, extra := range payload.Extra {
			if extra.Name != "Requested Seasons" {
				continue
			}
			var value string
			if json.Unmarshal(extra.Value, &value) != nil {
				http.Error(w, "请求季信息无效", 400)
				return
			}
			seen := map[int]bool{}
			for _, part := range strings.Split(value, ",") {
				n, err := strconv.Atoi(strings.TrimSpace(part))
				if err != nil || n < 0 || n > 999 {
					continue
				}
				if !seen[n] {
					seasons = append(seasons, strconv.Itoa(n))
					seen[n] = true
				}
			}
			break
		}
		if len(seasons) == 0 {
			io.WriteString(w, "ok")
			return
		}
	default:
		http.Error(w, "未知媒体类型", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.applyCompatSubscriptionDefaults(ctx, &input); err != nil {
		http.Error(w, "无法读取订阅设置", 503)
		return
	}
	_, failure := s.saveSubscriptionSeasons(ctx, input, seasons, nil)
	if failure != nil {
		http.Error(w, failure.message, failure.status)
		return
	}
	io.WriteString(w, "ok")
}

func existingApproval(ctx context.Context, tx *sql.Tx, kind string, m *nativeSubscriptionMetadata) (bool, error) {
	query := "SELECT EXISTS(SELECT 1 FROM " + subscriptionTable(kind) + " WHERE TMDBID=? AND NAME=? AND YEAR IS ?"
	args := []any{m.ID, m.Title, m.Year}
	if kind == "TV" {
		query += " AND SEASON=?"
		args = append(args, m.Season)
	}
	var exists bool
	err := tx.QueryRowContext(ctx, query+")", args...).Scan(&exists)
	return exists, err
}

type seerrApproval struct{ requester, domain string }

func (a seerrApproval) publish(ctx context.Context, tx *sql.Tx, kind string, id int64, m *nativeSubscriptionMetadata, event map[string]any) error {
	title := m.Title
	if m.Year != "" {
		title += " (" + m.Year + ")"
	}
	label, page := "电影", "movie_rss"
	if kind == "TV" {
		label, page = "电视剧", "tv_rss"
		title += " " + m.Season
	}
	body := "类型：" + label
	var note struct{ Vote float64 }
	if err := json.Unmarshal([]byte(m.Note), &note); err != nil {
		return err
	}
	if note.Vote != 0 {
		body += fmt.Sprintf("，评分：%.1f", note.Vote)
	}
	body += "，来自：第三方API请求"
	if a.requester != "" {
		body += "，用户：" + a.requester
	}
	event["classic_notice"] = map[string]string{"image": m.Image, "link": classicPageURL(a.domain, page)}
	reference := "seerr:" + kind + ":" + strconv.FormatInt(id, 10)
	return bus.EmitData(ctx, tx, "rss_added", reference+":"+time.Now().UTC().Format(time.RFC3339Nano), reference, title+" 已添加订阅", body, event)
}
