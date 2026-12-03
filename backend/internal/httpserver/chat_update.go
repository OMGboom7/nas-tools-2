package httpserver

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/maintenance"
	"github.com/0xforee/nas-tools/backend/internal/organization"
)

type chatUpdate struct {
	id, source, user, state string
	channel                 int64
}

func queueChatUpdate(ctx context.Context, tx *sql.Tx, id, source, user string, channel int64) error {
	if !organization.CopySupported {
		// Package updates only run on Linux. Hosts without process file locks
		// can return the release instructions in the original transaction.
		return bus.EmitUpdateResult(ctx, tx, id, source, user, channel, maintenance.ErrManualUpdate.Error())
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS GO_CHAT_UPDATES(
		ID TEXT PRIMARY KEY, SOURCE TEXT NOT NULL, USER_ID TEXT NOT NULL, CHANNEL_ID INTEGER NOT NULL, STATE TEXT NOT NULL);
		CREATE INDEX IF NOT EXISTS GO_CHAT_UPDATES_STATE ON GO_CHAT_UPDATES(STATE)`); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO GO_CHAT_UPDATES SELECT ?,?,?,?,'queued'
		WHERE NOT EXISTS(SELECT 1 FROM GO_CHAT_UPDATES WHERE STATE IN ('queued','running'))`, id, source, user, channel)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return bus.EmitUpdateResult(ctx, tx, id, source, user, channel, "已有系统更新请求正在处理。")
	}
	return bus.EmitInteractiveReply(ctx, tx, "system_update_ack", id, id, source, user, channel)
}

func (api *siteSigninAPI) chatUpdateTick(ctx context.Context, _ time.Time) error {
	var job chatUpdate
	err := api.system.Transaction(ctx, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='GO_CHAT_UPDATES')").Scan(&exists); err != nil || !exists {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT ID,SOURCE,USER_ID,CHANNEL_ID,STATE FROM GO_CHAT_UPDATES
			WHERE STATE IN ('queued','running') LIMIT 1`).Scan(&job.id, &job.source, &job.user, &job.channel, &job.state)
	})
	if errors.Is(err, sql.ErrNoRows) || err == nil && job.id == "" {
		return nil
	}
	if err != nil {
		return err
	}
	guard, err := (*api.login.guards).AcquireJob(ctx, "chat-system-update")
	if errors.Is(err, organization.ErrBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer guard.Close()

	if job.state == "running" {
		// The previous worker released its process lock without recording an
		// outcome. The package manager might already have replaced the binary.
		return api.finishChatUpdate(ctx, job, "interrupted", "上次更新结果未确认，请查看套件版本和日志。")
	}
	start := false
	err = api.system.Transaction(ctx, func(tx *sql.Tx) error {
		state := "running"
		if err := bus.CheckInteractiveChannel(ctx, tx, job.source, job.channel); errors.Is(err, bus.ErrState) {
			state = "cancelled"
		} else if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, "UPDATE GO_CHAT_UPDATES SET STATE=? WHERE ID=? AND STATE='queued'", state, job.id)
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
	// Use the same package detection, update lock and graceful restart as
	// the system settings page. No application transaction spans the update.
	state, message := "finished", ""
	if err := api.maintenance(true); err != nil {
		state, message = "failed", "系统更新未完成，请检查套件状态和服务日志。"
		if errors.Is(err, maintenance.ErrManualUpdate) {
			state, message = "manual", maintenance.ErrManualUpdate.Error()
		}
	}
	book, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return api.finishChatUpdate(book, job, state, message)
}

func (api *siteSigninAPI) finishChatUpdate(ctx context.Context, job chatUpdate, state, message string) error {
	return api.system.Transaction(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE GO_CHAT_UPDATES SET STATE=? WHERE ID=? AND STATE='running'", state, job.id)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil || n == 0 || message == "" {
			return err
		}
		err = bus.EmitUpdateResult(ctx, tx, job.id, job.source, job.user, job.channel, message)
		if errors.Is(err, bus.ErrState) {
			// A changed or removed channel can no longer receive the result.
			return nil
		}
		return err
	})
}
