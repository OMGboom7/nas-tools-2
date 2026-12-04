package httpserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/sitelogin"
)

func validChatRedoKey(s string) bool { return sitelogin.Hex(s, 64) }

// The provider receipt and its pending records are saved in one transaction.
// Null optional fields have the same meaning as in organization.GetUnknown.
func freezeChatRedo(ctx context.Context, tx *sql.Tx, job string) error {
	_, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS GO_CHAT_REDO_RECORDS(
		JOB TEXT NOT NULL, RECORD_ID INTEGER NOT NULL, PATH TEXT NOT NULL, DEST TEXT NOT NULL, MODE TEXT NOT NULL,
		REVIEW INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(JOB,RECORD_ID));
		INSERT INTO GO_CHAT_REDO_RECORDS(JOB,RECORD_ID,PATH,DEST,MODE)
		SELECT ?,ID,PATH,COALESCE(DEST,''),COALESCE(MODE,'') FROM TRANSFER_UNKNOWN WHERE STATE='N' AND PATH<>''`, job)
	return err
}

const currentChatRedoRows = ` FROM GO_CHAT_REDO_RECORDS r JOIN TRANSFER_UNKNOWN u ON u.ID=r.RECORD_ID
	AND u.STATE='N' AND u.PATH=r.PATH AND COALESCE(u.DEST,'')=r.DEST AND COALESCE(u.MODE,'')=r.MODE
	WHERE r.JOB=? AND r.REVIEW=1`

func (api organizationAPI) requestedRedoPlan(ctx context.Context, input legacyRedoInput, id int64, actor string) (organizationPlan, *recognitionFailure) {
	if input.ChatRequest == "" {
		return api.legacyRedoPlan(ctx, input.Flag, id, actor)
	}
	db, err := api.service.openNativeSubscriptionWriteDatabase()
	if err != nil {
		return organizationPlan{}, &recognitionFailure{503, "无法读取聊天请求记录"}
	}
	var r organization.UnknownRecord
	err = db.QueryRowContext(ctx, "SELECT u.ID,r.PATH,r.DEST,r.MODE,u.STATE"+currentChatRedoRows+" AND r.RECORD_ID=?", input.ChatRequest, id).Scan(&r.ID, &r.Path, &r.Dest, &r.Mode, &r.State)
	db.Close()
	if err != nil {
		return organizationPlan{}, &recognitionFailure{409, "此记录已处理、已变更或未列入本次聊天审核"}
	}
	return api.chatRedoPlan(ctx, r, actor)
}

func (api organizationAPI) chatRedoPlan(ctx context.Context, r organization.UnknownRecord, actor string) (organizationPlan, *recognitionFailure) {
	current, err := api.jobs.GetUnknown(ctx, r.ID)
	if err != nil || current != r {
		return organizationPlan{}, &recognitionFailure{409, "待处理记录已变更"}
	}
	plan, failure := api.legacyRedoPlan(ctx, "unidentification", r.ID, actor)
	if failure == nil && (plan.definition.Unknown == nil || *plan.definition.Unknown != r) {
		return organizationPlan{}, &recognitionFailure{409, "待处理记录已变更"}
	}
	return plan, failure
}

func (api organizationAPI) chatRedoRecords(w http.ResponseWriter, r *http.Request) {
	if !api.jobsAuthorized(w, r) {
		return
	}
	job := r.PathValue("job")
	after, err := strconv.ParseInt(defaultString(r.URL.Query().Get("after"), "0"), 10, 64)
	if !validChatRedoKey(job) || err != nil || after < 0 {
		writeAPIError(w, 400, 400, "无效的聊天请求或记录编号")
		return
	}
	db, err := api.service.openNativeSubscriptionWriteDatabase()
	if err != nil {
		writeAPIError(w, 503, 503, "无法读取整理数据库")
		return
	}
	defer db.Close()
	var table bool
	if err := db.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='GO_CHAT_REDO')").Scan(&table); err != nil {
		writeAPIError(w, 503, 503, "无法读取聊天请求")
		return
	}
	var state string
	if table {
		err = db.QueryRowContext(r.Context(), "SELECT STATE FROM GO_CHAT_REDO WHERE ID=?", job).Scan(&state)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			writeAPIError(w, 503, 503, "无法读取聊天请求")
			return
		}
	}
	if state == "" {
		writeAPIError(w, 404, 404, "找不到此聊天请求")
		return
	}
	rows, err := db.QueryContext(r.Context(), "SELECT r.RECORD_ID"+currentChatRedoRows+" AND r.RECORD_ID>? ORDER BY r.RECORD_ID LIMIT 101", job, after)
	if err != nil {
		writeAPIError(w, 503, 503, "无法读取待审核记录")
		return
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			writeAPIError(w, 503, 503, "无法读取待审核记录")
			return
		}
		ids = append(ids, id)
	}
	if rows.Err() != nil {
		writeAPIError(w, 503, 503, "无法读取待审核记录")
		return
	}
	more := len(ids) > 100
	if more {
		ids = ids[:100]
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": map[string]any{"ids": ids, "more": more}})
}

func runChatRedo(receiver *siteSigninAPI, ctx context.Context, job string) (string, string) {
	api := receiver.organizer
	db, err := api.service.openNativeSubscriptionWriteDatabase()
	if err != nil {
		return "failed", "无法读取未识别记录。"
	}
	defer db.Close()
	actor := "chat:" + job
	var after int64
	completed, review, failed := 0, 0, 0
	for {
		if ctx.Err() != nil {
			return "interrupted", "重新识别已中断，请核对整理任务和未识别记录。"
		}
		r := organization.UnknownRecord{State: "N"}
		err = db.QueryRowContext(ctx, `SELECT RECORD_ID,PATH,DEST,MODE FROM GO_CHAT_REDO_RECORDS
			WHERE JOB=? AND RECORD_ID>? ORDER BY RECORD_ID LIMIT 1`, job, after).Scan(&r.ID, &r.Path, &r.Dest, &r.Mode)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return "failed", "无法读取本次重新识别请求，请核对整理任务。"
		}
		after = r.ID
		step, cancel := context.WithTimeout(ctx, organization.ExecutionTimeout)
		outcome := api.runChatRedoRecord(step, r, actor)
		cancel()
		switch outcome {
		case "completed":
			completed++
		case "review":
			if _, err := db.ExecContext(ctx, "UPDATE GO_CHAT_REDO_RECORDS SET REVIEW=1 WHERE JOB=? AND RECORD_ID=?", job, r.ID); err != nil {
				return "failed", "无法保存待审核记录。"
			}
			review++
		default:
			failed++
		}
	}
	if after == 0 {
		return "finished", "当前没有待重新识别的记录。"
	}
	message := fmt.Sprintf("重新识别完成 %d 条，待确认 %d 条，未完成 %d 条。", completed, review, failed)
	if review > 0 {
		link := "/organization?chatRedo=" + job + "#record-redo"
		if cfg, err := api.service.configStore.Snapshot(); err == nil {
			domain := classicPageURL(text(objectValue(cfg["app"])["domain"]), "organization")
			if u, e := url.Parse(domain); e == nil && u.Host != "" {
				link = u.Scheme + "://" + u.Host + strings.TrimRight(u.EscapedPath(), "/") + link
			}
		}
		message += " 请在媒体整理页审核待确认记录：" + link
	}
	if failed > 0 {
		return "failed", message
	}
	if review > 0 {
		return "needs_review", message
	}
	return "finished", message
}

func (api organizationAPI) runChatRedoRecord(ctx context.Context, r organization.UnknownRecord, actor string) string {
	plan, failure := api.chatRedoPlan(ctx, r, actor)
	if failure != nil {
		return "failed"
	}
	if organization.MoveMode(plan.Mode) || organization.RemoteMode(plan.Mode) || len(plan.partitions) > 1 {
		return "review"
	}
	fresh, failure := api.chatRedoPlan(ctx, r, actor)
	if failure != nil || plan.Fingerprint != fresh.Fingerprint {
		return "failed"
	}
	job, _, err := api.reserveRunLegacyPlan(ctx, fresh, actor, false)
	if err != nil || job.State != "completed" || job.UnknownState != "resolved" {
		return "failed"
	}
	return "completed"
}
