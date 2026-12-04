package httpserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/maintenance"
	"github.com/0xforee/nas-tools/backend/internal/organization"
)

// Table and event names are fixed by the server. Keep the original update
// ledger and lock so pending updates survive upgrades.
type chatJobSpec struct {
	table, guard, event, title, interrupted string
	run                                     func(*siteSigninAPI, context.Context, string) (string, string)
}

var chatJobs = map[string]chatJobSpec{
	"/ptt": {"GO_CHAT_TRANSFERS", "chat-download-transfer", "chat_transfer", "下载文件转移", "上次转移结果未确认，请核对整理批次和下载器记录。", runChatTransfer},
	"/rst": {"GO_CHAT_SYNC", "chat-directory-sync", "chat_sync", "目录同步", "上次目录同步结果未确认，请查看同步历史与整理任务。", runChatSync},
	"/utf": {"GO_CHAT_REDO", "chat-unknown-redo", "chat_redo", "重新识别", "上次重新识别已中断，请核对未识别记录和整理任务。", runChatRedo},
	"/ptr": {"GO_CHAT_REMOVALS", "chat-auto-remove", "chat_auto_remove", "自动删种", "上次自动删种结果未确认，请核对下载器状态和删种通知。", runChatRemoval},
	"/udt": {"GO_CHAT_UPDATES", "chat-system-update", "system_update", "系统更新", "上次更新结果未确认，请查看套件版本和日志。", runChatUpdate},
	"/rss": {"GO_CHAT_RSS_SCANS", "chat-subscription-rss", "subscription_rss", "RSS 订阅下载", "上次 RSS 下载结果未确认，请核对订阅与下载记录。", runChatRSS},
	"/ssa": {"GO_CHAT_SUBSCRIPTION_SEARCHES", "chat-subscription-search", "subscription_search", "订阅搜索", "上次搜索结果未确认，请核对订阅与下载记录。", runChatSubscriptionSearch},
}

type chatJob struct {
	id, source, user, state string
	channel                 int64
}

func (spec chatJobSpec) queue(ctx context.Context, tx *sql.Tx, api *siteSigninAPI, id, source, user string, channel int64) error {
	if !organization.CopySupported {
		message := "当前平台不支持运行此聊天任务。"
		if spec.event == "system_update" {
			message = maintenance.ErrManualUpdate.Error()
		}
		return bus.EmitChatJobResult(ctx, tx, spec.event+"_result", id, source, user, channel, spec.title, message)
	}
	table := spec.table
	if _, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+table+`(
		ID TEXT PRIMARY KEY, SOURCE TEXT NOT NULL, USER_ID TEXT NOT NULL, CHANNEL_ID INTEGER NOT NULL, STATE TEXT NOT NULL);`+
		"CREATE INDEX IF NOT EXISTS "+table+"_STATE ON "+table+"(STATE)"); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "INSERT INTO "+table+" SELECT ?,?,?,?,'queued' WHERE NOT EXISTS(SELECT 1 FROM "+table+" WHERE STATE IN ('queued','running'))", id, source, user, channel)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return bus.EmitChatJobResult(ctx, tx, spec.event+"_result", id, source, user, channel, spec.title, "已有"+spec.title+"请求正在处理。")
	}
	if spec.event == "chat_transfer" {
		if err := api.freezeChatTransfer(ctx, tx, id); err != nil {
			return err
		}
	}
	if spec.event == "chat_sync" {
		if err := api.freezeChatSync(ctx, tx, id); err != nil {
			return err
		}
	}
	if spec.event == "chat_redo" {
		if err := freezeChatRedo(ctx, tx, id); err != nil {
			return err
		}
	}
	if spec.event == "chat_auto_remove" {
		if err := freezeChatRemovalRules(ctx, tx, id); err != nil {
			return err
		}
	}
	return bus.EmitInteractiveReply(ctx, tx, spec.event+"_ack", id, id, source, user, channel)
}

func (spec chatJobSpec) tick(ctx context.Context, api *siteSigninAPI) error {
	var job chatJob
	err := api.system.Transaction(ctx, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)", spec.table).Scan(&exists); err != nil || !exists {
			return err
		}
		return tx.QueryRowContext(ctx, "SELECT ID,SOURCE,USER_ID,CHANNEL_ID,STATE FROM "+spec.table+" WHERE STATE IN ('queued','running') LIMIT 1").Scan(&job.id, &job.source, &job.user, &job.channel, &job.state)
	})
	if errors.Is(err, sql.ErrNoRows) || err == nil && job.id == "" {
		return nil
	}
	if err != nil {
		return err
	}
	guard, err := (*api.login.guards).AcquireJob(ctx, spec.guard)
	if errors.Is(err, organization.ErrBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer guard.Close()

	if job.state == "running" {
		// A worker released its process lock without recording an outcome.
		// The package manager or downloader might already have acted.
		return spec.finish(ctx, api, job, "interrupted", spec.interrupted)
	}
	start := false
	err = api.system.Transaction(ctx, func(tx *sql.Tx) error {
		state := "running"
		if err := bus.CheckInteractiveChannel(ctx, tx, job.source, job.channel); errors.Is(err, bus.ErrState) {
			state = "cancelled"
		} else if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, "UPDATE "+spec.table+" SET STATE=? WHERE ID=? AND STATE='queued'", state, job.id)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		start = n == 1 && state == "running"
		return err
	})
	if err != nil || !start {
		return err
	}
	state, message := spec.run(api, ctx, job.id)
	book, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return spec.finish(book, api, job, state, message)
}

func (spec chatJobSpec) finish(ctx context.Context, api *siteSigninAPI, job chatJob, state, message string) error {
	return api.system.Transaction(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE "+spec.table+" SET STATE=? WHERE ID=? AND STATE='running'", state, job.id)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil || n == 0 || message == "" {
			return err
		}
		kind := spec.event + "_result"
		if (spec.event == "chat_sync" || spec.event == "chat_transfer") && state == "needs_review" {
			kind = spec.event + "_review"
		}
		err = bus.EmitChatJobResult(ctx, tx, kind, job.id, job.source, job.user, job.channel, spec.title, message)
		if errors.Is(err, bus.ErrState) {
			return nil // The original channel can no longer receive this result.
		}
		return err
	})
}

func runChatUpdate(api *siteSigninAPI, _ context.Context, _ string) (string, string) {
	err := api.maintenance(true)
	if errors.Is(err, maintenance.ErrManualUpdate) {
		return "manual", maintenance.ErrManualUpdate.Error()
	}
	if err != nil {
		return "failed", "系统更新未完成，请检查套件状态和服务日志。"
	}
	return "finished", ""
}

func runChatRSS(api *siteSigninAPI, ctx context.Context, _ string) (string, string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	result, failure := api.subscriptions.feeds.execute(ctx)
	if failure != nil {
		if failure.status == 409 {
			return "busy", "RSS 订阅下载正在运行。"
		}
		return "failed", "RSS 订阅下载未完成，请核对订阅与下载记录。"
	}
	message := fmt.Sprintf("本次扫描 %d 项订阅，已提交 %d 项下载，失败 %d 项。", result.Subscriptions, result.Submitted, result.Failed)
	if result.Failed > 0 {
		return "failed", message
	}
	return "finished", message
}

func runChatSubscriptionSearch(api *siteSigninAPI, ctx context.Context, _ string) (string, string) {
	search := api.subscriptions
	if !search.batchMu.TryLock() {
		return "busy", "订阅搜索正在运行。"
	}
	defer search.batchMu.Unlock()
	groups, err := search.searchBatchGroups(ctx, []string{"R"})
	if err != nil {
		return "failed", "无法读取订阅搜索队列。"
	}
	failed := search.runSearchGroups(ctx, groups, nil)
	if ctx.Err() != nil {
		return "interrupted", "订阅搜索已中断，请核对订阅与下载记录。"
	}
	if failed > 0 {
		return "failed", fmt.Sprintf("%d 项订阅搜索失败或需要核对，请查看订阅与下载记录。", failed)
	}
	if len(groups) == 0 {
		return "finished", "当前没有待搜索的订阅。"
	}
	return "finished", "订阅搜索已结束，请查看订阅与下载记录。"
}
