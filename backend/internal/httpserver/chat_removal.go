package httpserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
)

type chatRemovalService struct {
	path      string
	database  subscriptionService
	downloads downloadService
}

// A delayed message must not apply a new rule, a stronger action, or a new
// downloader. Inventory is evaluated by the normal executor at execution time.
func freezeChatRemovalRules(ctx context.Context, tx *sql.Tx, job string) error {
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS GO_CHAT_REMOVAL_RULES (
		JOB TEXT NOT NULL,TASK INTEGER NOT NULL,DIGEST TEXT NOT NULL,PRIMARY KEY(JOB,TASK))`); err != nil {
		return err
	}
	tasks, err := removalTasks(ctx, tx, 0)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if !task.active() {
			continue
		}
		client, err := removalTaskClient(ctx, tx, task)
		if err != nil && !errors.Is(err, downloaderconfig.ErrNotFound) {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO GO_CHAT_REMOVAL_RULES VALUES(?,?,?)", job, task.ID, bus.Hash([]any{task, client})); err != nil {
			return err
		}
	}
	return nil
}

func runChatRemoval(api *siteSigninAPI, ctx context.Context, job string) (string, string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	service := api.removal
	db, err := service.database.openNativeSubscriptionWriteDatabase()
	if err != nil {
		return "failed", "无法读取自动删种任务。"
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "SELECT TASK,DIGEST FROM GO_CHAT_REMOVAL_RULES WHERE JOB=? ORDER BY rowid", job)
	if err != nil {
		return "failed", "无法读取本次自动删种请求。"
	}
	type savedRule struct {
		id     int64
		digest string
	}
	var rules []savedRule
	for rows.Next() {
		var r savedRule
		if err = rows.Scan(&r.id, &r.digest); err != nil {
			break
		}
		rules = append(rules, r)
	}
	readErr := rows.Err()
	rows.Close()
	if err != nil || readErr != nil {
		return "failed", "无法读取本次自动删种请求。"
	}

	if len(rules) == 0 {
		return "finished", "当前没有启用且设置了运行周期的自动删种任务。"
	}
	finished, changed, failed := 0, 0, 0
	for _, r := range rules {
		if ctx.Err() != nil {
			return "interrupted", "自动删种已中断，请核对下载器状态和删种通知。"
		}
		tasks, err := removalTasks(ctx, db, r.id)
		if err != nil {
			failed++
			continue
		}
		if len(tasks) != 1 {
			changed++
			continue
		}
		task := tasks[0]
		client, err := removalTaskClient(ctx, db, task)
		if err != nil {
			failed++
			continue
		}
		if bus.Hash([]any{task, client}) != r.digest {
			changed++
			continue
		}
		_, err = runRemovalTask(ctx, service.path, db, service.downloads, task, client, true, nil)
		if err != nil {
			failed++
			continue
		}
		finished++
	}
	message := fmt.Sprintf("已检查 %d 项任务，因配置变更跳过 %d 项，未完成 %d 项。种子处理结果请查看删种通知与下载器。", finished, changed, failed)
	if failed > 0 {
		return "failed", message
	}
	return "finished", message
}
