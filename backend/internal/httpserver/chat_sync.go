package httpserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/sitelogin"
)

const chatSyncPrefix = "/rst 确认 "

func chatSyncConfirmation(command string) (string, bool) {
	key, ok := strings.CutPrefix(command, chatSyncPrefix)
	return key, ok && sitelogin.Hex(key, 64)
}

func (api *siteSigninAPI) freezeChatSync(ctx context.Context, tx *sql.Tx, job string) error {
	records, err := organization.EnabledManualSyncRecords(ctx, tx)
	if err != nil {
		return err
	}
	cfg, err := api.organizer.service.configStore.Snapshot()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS GO_CHAT_SYNC_SCOPE(
		JOB TEXT PRIMARY KEY, SELECTION TEXT NOT NULL, CONFIG TEXT NOT NULL, REVIEW TEXT NOT NULL DEFAULT '', CONFIRMED INTEGER NOT NULL DEFAULT 0);
		INSERT INTO GO_CHAT_SYNC_SCOPE(JOB,SELECTION,CONFIG) VALUES(?,?,?)`, job, organization.Digest(records), organization.Digest(cfg))
	return err
}

func confirmChatSync(ctx context.Context, tx *sql.Tx, source siteSigninRemoteSource, key, user, original string) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='GO_CHAT_SYNC_SCOPE')").Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return bus.ErrState
	}
	var state string
	err := tx.QueryRowContext(ctx, "SELECT STATE FROM GO_CHAT_SYNC WHERE ID=? AND SOURCE=? AND USER_ID=? AND CHANNEL_ID=?", original, source.digest, user, source.channel.ID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return bus.ErrState
	}
	if err != nil {
		return err
	}
	reply := func(message string) error {
		return bus.EmitChatJobResult(ctx, tx, "chat_sync_result", key, source.digest, user, source.channel.ID, "目录同步", message)
	}
	if state != "needs_review" {
		return reply("此请求当前没有待确认的目录同步。")
	}
	result, err := tx.ExecContext(ctx, `UPDATE GO_CHAT_SYNC SET STATE='queued' WHERE ID=? AND STATE='needs_review'
		AND NOT EXISTS(SELECT 1 FROM GO_CHAT_SYNC WHERE STATE IN ('queued','running'))`, original)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return reply("已有目录同步正在运行，请待其结束后重新发送确认。")
	}
	result, err = tx.ExecContext(ctx, "UPDATE GO_CHAT_SYNC_SCOPE SET CONFIRMED=1 WHERE JOB=? AND REVIEW<>'' AND CONFIRMED=0", original)
	if err != nil {
		return err
	}
	n, err = result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return bus.ErrState
	}
	return reply("已收到远端同步确认，将重新核对原目录与存储账户。")
}

func runChatSync(receiver *siteSigninAPI, ctx context.Context, job string) (string, string) {
	api := *receiver.organizer
	db, err := api.service.openNativeSubscriptionWriteDatabase()
	if err != nil {
		return "failed", "无法打开目录同步数据库。"
	}
	defer db.Close()
	var selection, configDigest, review string
	var confirmed bool
	if err = db.QueryRowContext(ctx, "SELECT SELECTION,CONFIG,REVIEW,CONFIRMED FROM GO_CHAT_SYNC_SCOPE WHERE JOB=?", job).Scan(&selection, &configDigest, &review, &confirmed); err != nil {
		return "failed", "无法读取原目录同步请求。"
	}
	cfg, err := api.service.configStore.Snapshot()
	if err != nil {
		return "failed", "无法读取目录同步配置。"
	}
	records, err := organization.EnabledManualSyncRecords(ctx, db)
	if err != nil {
		return "failed", "无法读取已启用的同步目录。"
	}
	if selection != organization.Digest(records) || configDigest != organization.Digest(cfg) {
		return "cancelled", "目录或配置已变更，请核对后重新发送 /rst。"
	}
	if len(records) == 0 {
		return "finished", "当前没有启用的同步目录。"
	}

	api.manualRemote = &manualRemoteRun{actor: "chat:" + job, records: make(map[int64]manualRemoteRecord)}
	var descriptions []string
	bindings := map[int64]string{}
	move := false
	for _, r := range records {
		if r.Rename == 0 {
			continue
		}
		if err := api.inspectManualRecognition(ctx, r, true); err != nil {
			return "failed", "无法核对识别整理目录或远端存储，请检查目录同步配置。"
		}
		if saved, ok := api.manualRemote.records[r.ID]; ok {
			mode := manualRecognitionMode(r, cfg)
			move = move || organization.MoveMode(mode)
			dest := r.Dest
			if dest == "" {
				dest = "按媒体类型选择已配置的媒体库"
			}
			descriptions = append(descriptions, fmt.Sprintf("#%d %s　%q → %q", r.ID, organization.ModeLabel(mode), r.Source, dest))
			bindings[r.ID] = organization.Digest(saved.binding)
		}
	}
	if len(bindings) > 0 {
		current := organization.Digest([]any{selection, configDigest, bindings})
		if !confirmed {
			if _, err = db.ExecContext(ctx, "UPDATE GO_CHAT_SYNC_SCOPE SET REVIEW=? WHERE JOB=?", current, job); err != nil {
				return "failed", "无法保存待确认的远端同步范围。"
			}
			details := strings.Join(descriptions, "\n")
			if len(details) > 1000 {
				details = fmt.Sprintf("其中 %d 个目录使用远端识别整理，请在同步目录设置中核对启用项及其目标。", len(bindings))
			}
			message := "本次将同步 " + strconv.Itoa(len(records)) + " 个已启用目录。\n" + details + "\n请确认目标由本服务独占、旧写入程序已停止，并允许保留远端恢复副本。"
			if move {
				message += " 移动目录还会在核验目标后移除对应源文件。"
			}
			return "needs_review", message + "\n同意本次范围后，请回复 " + chatSyncPrefix + job
		}
		if review != current {
			return "cancelled", "远端同步范围或存储账户已变更，请重新发送 /rst 核对。"
		}
		api.manualRemote.options = manualSyncOptions{ConfirmOldExecutorsStopped: true, ConfirmRemoteExclusive: true, ConfirmRemoteRecoveryCopy: true, ConfirmSourceRemoval: move}
	}
	api.manualRemote.records = make(map[int64]manualRemoteRecord)
	check := func(ctx context.Context, r organization.SyncRecord) error {
		snapshot, err := api.service.configStore.Snapshot()
		if err != nil || organization.Digest(snapshot) != configDigest {
			return organization.ErrState
		}
		if err := api.checkManualRecognition(ctx, r); err != nil {
			return err
		}
		record, prepared := api.manualRemote.records[r.ID]
		expected, reviewed := bindings[r.ID]
		if reviewed != prepared || prepared && (record.configDigest != configDigest || organization.Digest(record.binding) != expected) {
			return organization.ErrState
		}
		return nil
	}
	rec := &organization.ManualRecognition{Check: check, Run: api.runManualRecognition}
	if err = organization.RunReviewedManualSync(ctx, receiver.configPath, selection, rec); err != nil {
		if ctx.Err() != nil {
			return "interrupted", "目录同步已中断，请核对同步历史和整理任务。"
		}
		return "failed", "目录同步未全部完成，请核对同步历史、整理任务和服务日志。"
	}
	return "finished", fmt.Sprintf("已完成本次 %d 个目录的同步扫描。", len(records))
}
