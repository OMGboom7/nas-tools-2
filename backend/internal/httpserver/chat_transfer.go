package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/organization"
)

func manualTransferEnabled(d downloaderconfig.Downloader) bool {
	return d.Enabled == 1 && d.Transfer == 1 && d.Type != "pan115" && d.Type != "pikpak"
}

type transferSelection struct {
	ID     string
	Digest string
}

func selectedTransfers(rows []downloaderconfig.Downloader) []transferSelection {
	var selected []transferSelection
	for _, d := range rows {
		if manualTransferEnabled(d) {
			selected = append(selected, transferSelection{strconv.FormatInt(d.ID, 10), organization.Digest(d)})
		}
	}
	return selected
}

func (api *siteSigninAPI) freezeChatTransfer(ctx context.Context, tx *sql.Tx, job string) error {
	rows, err := downloaderconfig.ListIn(ctx, tx)
	if err != nil {
		return err
	}
	cfg, err := api.organizer.service.configStore.Snapshot()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS GO_CHAT_TRANSFER_SCOPE(
		JOB TEXT PRIMARY KEY, CONFIG TEXT NOT NULL, SELECTION TEXT NOT NULL, REVIEW TEXT NOT NULL DEFAULT '', ACTOR TEXT NOT NULL DEFAULT '', OPTIONS TEXT NOT NULL DEFAULT '{}');
		INSERT INTO GO_CHAT_TRANSFER_SCOPE(JOB,CONFIG,SELECTION) VALUES(?,?,?)`, job, organization.Digest(cfg), organization.Digest(selectedTransfers(rows)))
	return err
}

type chatTransferTask struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Evidence string `json:"evidence"`
}
type chatTransferGroup struct {
	Scope downloadMonitorReview `json:"scope"`
	Tasks []chatTransferTask    `json:"tasks"`
}

func completionEvidence(c downloadCompletionReview) string {
	// Review is read-only. The approving administrator is recorded at execution.
	c.Actor, c.Fingerprint = "", ""
	return organization.Digest(c)
}

func runChatTransfer(receiver *siteSigninAPI, ctx context.Context, job string) (string, string) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Hour)
	defer cancel()
	api := receiver.organizer
	db, err := api.service.openNativeSubscriptionWriteDatabase()
	if err != nil {
		return "failed", "无法读取下载整理请求。"
	}
	defer db.Close()
	var configDigest, selection, raw, actor, opts string
	if err := db.QueryRowContext(ctx, "SELECT CONFIG,SELECTION,REVIEW,ACTOR,OPTIONS FROM GO_CHAT_TRANSFER_SCOPE WHERE JOB=?", job).Scan(&configDigest, &selection, &raw, &actor, &opts); err != nil {
		return "failed", "无法读取原下载整理范围。"
	}
	rows, err := api.service.downloaders.List(ctx)
	if err != nil {
		return "failed", "无法读取下载器。"
	}
	selected := selectedTransfers(rows)
	cfg, err := api.service.configStore.Snapshot()
	if err != nil || organization.Digest(cfg) != configDigest || organization.Digest(selected) != selection {
		return "cancelled", "下载器或整理配置已变更，请重新发送 /ptt。"
	}
	guard, err := api.jobs.AcquireJob(ctx, "native-download-monitor")
	if err != nil {
		return "failed", "无法取得下载整理任务锁，请待当前整理结束后重新发送 /ptt。"
	}
	defer guard.Close()
	if actor == "" {
		groups, total, unresolved, err := api.collectChatTransfers(ctx, selected)
		if err != nil {
			return "failed", "无法核对下载器与已完成任务，请检查下载器配置。"
		}
		if total == 0 && unresolved > 0 {
			return "failed", fmt.Sprintf("有 %d 个任务未能核对，请检查下载器与文件映射。", unresolved)
		}
		if total == 0 {
			return "finished", "当前没有需要转移的已完成任务。"
		}
		data, err := json.Marshal(groups)
		if err != nil {
			return "failed", "无法保存任务清单。"
		}
		if _, err = db.ExecContext(ctx, "UPDATE GO_CHAT_TRANSFER_SCOPE SET REVIEW=? WHERE JOB=?", string(data), job); err != nil {
			return "failed", "无法保存任务清单。"
		}
		link := "/services?chatTransfer=" + job + "#manual-download-transfer"
		if u, e := url.Parse(classicPageURL(text(objectValue(cfg["app"])["domain"]), "services")); e == nil && u.Host != "" {
			link = u.Scheme + "://" + u.Host + strings.TrimRight(u.EscapedPath(), "/") + link
		}
		message := fmt.Sprintf("本次有 %d 个已完成任务。", total)
		if unresolved > 0 {
			message += fmt.Sprintf("另有 %d 个任务未能核对，已跳过。", unresolved)
		}
		return "needs_review", message + "请以管理员身份打开服务页核对任务并确认转移：" + link
	}
	var groups []chatTransferGroup
	var options manualDownloadOptions
	if json.Unmarshal([]byte(raw), &groups) != nil || len(groups) == 0 || json.Unmarshal([]byte(opts), &options) != nil {
		return "failed", "无法读取已确认的任务清单。"
	}
	for _, g := range groups {
		scope, failure := api.downloadMonitorScope(ctx, g.Scope.Lease.IDs, false, g.Scope.Lease.Remote)
		if failure != nil || organization.Digest(scope.Lease) != organization.Digest(g.Scope.Lease) || options.check(scope) != nil {
			return "cancelled", "下载目录、存储账户或操作范围已变更，请重新发送 /ptt。"
		}
	}
	done, failed := 0, 0
	for _, g := range groups {
		id := g.Scope.Lease.IDs[0]
		for _, t := range g.Tasks {
			if ctx.Err() != nil || !api.auth.service.IsAdministrator(actor) {
				return "interrupted", "下载整理已中断，请核对已有批次。"
			}
			if err := api.transferCompletedTask(ctx, g.Scope, downloadCompletionInput{id, t.ID}, actor, options, t.Evidence); err != nil {
				failed++
			} else {
				done++
			}
		}
	}
	message := fmt.Sprintf("已核对 %d 个下载整理任务，另有 %d 个需要检查。请查看整理批次和下载器记录。", done, failed)
	if failed > 0 {
		return "failed", message
	}
	return "finished", message
}

func (api *organizationAPI) collectChatTransfers(ctx context.Context, selected []transferSelection) ([]chatTransferGroup, int, int, error) {
	var groups []chatTransferGroup
	total, unresolved := 0, 0
	for _, d := range selected {
		scope, failure := api.downloadMonitorScope(ctx, []string{d.ID}, true)
		if failure != nil || scope.Lease.Downloaders[d.ID] != d.Digest {
			return nil, 0, 0, errors.New("无法核对已启用下载器的配置与已完成任务。")
		}
		group := chatTransferGroup{Scope: scope}
		for _, id := range scope.Candidates[d.ID] {
			if _, err := api.jobs.FindDownloadBatch(ctx, d.ID, id); err == nil {
				continue
			} else if !errors.Is(err, organization.ErrNotFound) {
				return nil, 0, 0, errors.New("无法核对已有下载整理批次。")
			}
			c, failure := api.reviewDownloadCompletion(ctx, downloadCompletionInput{d.ID, id}, "")
			if failure != nil {
				if ctx.Err() != nil {
					return nil, 0, 0, ctx.Err()
				}
				unresolved++
				continue
			}
			if c.Eligible {
				group.Tasks = append(group.Tasks, chatTransferTask{id, c.Task.Name, completionEvidence(c)})
			}
		}
		group.Scope.Candidates = nil
		if len(group.Tasks) > 0 {
			groups = append(groups, group)
			total += len(group.Tasks)
		}
	}
	return groups, total, unresolved, nil
}

func (api *siteSigninAPI) transferApproval(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeAPIError(w, 405, 405, "请选择查看或提交")
		return
	}
	if api.organizer == nil {
		writeAPIError(w, 503, 503, "下载整理服务不可用")
		return
	}
	claims, err := api.organizer.auth.service.VerifyToken(r.Header.Get("Authorization"))
	if err != nil {
		writeAPIError(w, 401, 401, "登录状态无效或已过期")
		return
	}
	if !api.organizer.auth.service.IsAdministrator(claims.Username) {
		writeAPIError(w, 403, 403, "仅管理员可以审核下载整理")
		return
	}
	job := r.PathValue("job")
	if !validChatRedoKey(job) {
		writeAPIError(w, 400, 400, "聊天请求编号无效")
		return
	}
	var options manualDownloadOptions
	if r.Method == "POST" && !decodeOrganizationRequest(w, r, &options, "下载整理确认无效") {
		return
	}
	var groups []chatTransferGroup
	var failure *recognitionFailure
	err = api.system.Transaction(r.Context(), func(tx *sql.Tx) error {
		ctx := r.Context()
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='GO_CHAT_TRANSFERS')").Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return sql.ErrNoRows
		}
		var state, source, raw string
		var channel int64
		if err := tx.QueryRowContext(ctx, "SELECT j.STATE,j.SOURCE,j.CHANNEL_ID,s.REVIEW FROM GO_CHAT_TRANSFERS j JOIN GO_CHAT_TRANSFER_SCOPE s ON s.JOB=j.ID WHERE j.ID=?", job).Scan(&state, &source, &channel, &raw); err != nil {
			return err
		}
		if state != "needs_review" {
			return bus.ErrState
		}
		if err := bus.CheckInteractiveChannel(ctx, tx, source, channel); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &groups); err != nil {
			return err
		}
		if r.Method == "GET" {
			return nil
		}
		for _, g := range groups {
			if failure = options.check(g.Scope); failure != nil {
				return nil
			}
		}
		res, err := tx.ExecContext(ctx, "UPDATE GO_CHAT_TRANSFERS SET STATE='queued' WHERE ID=? AND STATE='needs_review' AND NOT EXISTS(SELECT 1 FROM GO_CHAT_TRANSFERS WHERE STATE IN ('queued','running'))", job)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return bus.ErrState
		}
		data, err := json.Marshal(options)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE GO_CHAT_TRANSFER_SCOPE SET ACTOR=?,OPTIONS=? WHERE JOB=?", claims.Username, string(data), job)
		return err
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeAPIError(w, 404, 404, "找不到此聊天请求")
	case errors.Is(err, bus.ErrState):
		writeAPIError(w, 409, 409, "请求已处理、原渠道已变更或已有整理正在运行")
	case err != nil:
		writeAPIError(w, 503, 503, "无法读取或保存聊天整理请求")
	case failure != nil:
		writeAPIError(w, failure.status, failure.status, failure.message)
	default:
		type summary struct {
			Name  string   `json:"name"`
			Mode  string   `json:"mode"`
			Tasks []string `json:"tasks"`
		}
		var result []summary
		if r.Method == "GET" {
			for _, g := range groups {
				s := g.Scope.Sources[0]
				row := summary{Name: s.Name, Mode: organization.ModeLabel(s.Mode)}
				for _, t := range g.Tasks {
					row.Tasks = append(row.Tasks, t.Name+" ("+t.ID+")")
				}
				result = append(result, row)
			}
		}
		writeJSON(w, 200, map[string]any{"success": true, "code": 0, "data": result})
	}
}
