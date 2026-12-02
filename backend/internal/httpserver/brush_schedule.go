package httpserver

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/crontab"
	"github.com/0xforee/nas-tools/backend/internal/organization"
)

const brushInterval = 5 * time.Minute

// The classic installation owns the helper's stdin. Closing it (including a
// parent crash) cancels in-flight work and joins the worker before exit.
func BrushScheduleCommand(path string, lifetime io.Reader) error {
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	wait := startBrushSchedule(ctx, path, true)
	_, err = io.Copy(io.Discard, lifetime)
	cancel()
	wait()
	return err
}

func startBrushSchedule(ctx context.Context, path string, dispatch bool) func() {
	dbPath := (config.Application{Path: path}).UserDatabasePath()
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTicker(brushInterval)
		defer timer.Stop()
		var deliver <-chan time.Time
		if dispatch {
			d := time.NewTicker(15 * time.Second)
			defer d.Stop()
			deliver = d.C
		}
		if err := recoverScheduledBrushReceipts(ctx, dbPath); err != nil && ctx.Err() == nil {
			slog.Warn("刷流下载回执将在下次调度核对")
		}
		for {
			var err error
			select {
			case <-ctx.Done():
				return
			case <-deliver:
				err = deliverScopedNotices(ctx, path, dbPath, (*bus.Store).PendingBrushNotices)
			case <-timer.C:
				receiptErr := recoverScheduledBrushReceipts(ctx, dbPath)
				err = errors.Join(receiptErr, brushScheduleTick(ctx, path, dbPath))
			}
			if err != nil && ctx.Err() == nil && !errors.Is(err, organization.ErrBusy) {
				slog.Warn("刷流维护未完成，将在下次调度核对")
			}
		}
	}()
	return func() { <-done }
}

func recoverScheduledBrushReceipts(ctx context.Context, dbPath string) error {
	db, err := (subscriptionService{databasePath: dbPath}).openNativeSubscriptionWriteDatabase()
	if err != nil {
		return err
	}
	defer db.Close()
	var exists bool
	err = db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='GO_BRUSH_SUBMISSION')").Scan(&exists)
	if err != nil || !exists {
		return err
	}
	var pending bool
	err = db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM GO_BRUSH_SUBMISSION WHERE task_id IS NOT NULL)").Scan(&pending)
	if err != nil || !pending {
		return err
	}
	if _, err = db.ExecContext(ctx, brushReceiptSchema); err != nil {
		return err
	}
	_, err = reconcileBrushReceipts(ctx, db, dbPath, 0)
	return err
}

// A Y task with a valid RSS interval or cron started the old maintenance timer.
// Once active it maintained both Y and S tasks, including those without a schedule.
func brushScheduledTasks(ctx context.Context, db *sql.DB) ([]brushAccountingRequest, error) {
	rows, err := db.QueryContext(ctx, `SELECT t.ID,COALESCE(t.DOWNLOADER,''),t.STATE,COALESCE(t.INTEVAL,''),COALESCE(d.TYPE,''),COALESCE(d.ENABLED,0) FROM SITE_BRUSH_TASK t LEFT JOIN DOWNLOADER d ON d.ID=t.DOWNLOADER WHERE t.STATE IN ('Y','S') ORDER BY t.ID`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []brushAccountingRequest
	armed := false
	for rows.Next() {
		var q brushAccountingRequest
		var state, interval, kind string
		var enabled int
		if err = rows.Scan(&q.TaskID, &q.Downloader, &state, &interval, &kind, &enabled); err != nil {
			return nil, err
		}
		interval = strings.TrimSpace(interval)
		if state == "Y" && (crontab.IsDecimal(interval) || strings.Count(interval, " ") == 4) {
			_, err := parseRSSSchedule(interval, time.Local)
			// APScheduler accepts an all-zero numeric interval as a one-second RSS job.
			if err == nil || crontab.IsDecimal(interval) && strings.Trim(interval, "0") == "" {
				armed = true
			}
		}
		if enabled == 1 && (kind == "qbittorrent" || kind == "transmission") {
			tasks = append(tasks, q)
		}
	}
	if !armed {
		tasks = nil
	}
	return tasks, rows.Err()
}

func brushScheduleTick(ctx context.Context, path, dbPath string) error {
	if organization.CopySupported {
		locks, err := organization.OpenJobLocks(dbPath)
		if err != nil {
			return err
		}
		guard, err := locks.AcquireJob(ctx, "brush-maintenance-scheduler")
		if err != nil {
			return err
		}
		defer guard.Close()
	}
	db, err := (subscriptionService{databasePath: dbPath}).openNativeSubscriptionWriteDatabase()
	if err != nil {
		return err
	}
	defer db.Close()
	tasks, err := brushScheduledTasks(ctx, db)
	if err != nil || len(tasks) == 0 {
		return err
	}
	// Prevent another serving process with a staggered ticker from re-running the same cycle.
	if _, err = db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS GO_BRUSH_SCHEDULE(id INTEGER PRIMARY KEY,last_run INTEGER NOT NULL)"); err != nil {
		return err
	}
	result, err := db.ExecContext(ctx, `INSERT INTO GO_BRUSH_SCHEDULE VALUES(1,unixepoch()) ON CONFLICT(id) DO UPDATE SET last_run=excluded.last_run WHERE last_run<=excluded.last_run-300 OR last_run>excluded.last_run`)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if n != 1 || err != nil {
		return err
	}
	link := brushPageLink(path)
	var failed error
	for _, q := range tasks {
		if err := ctx.Err(); err != nil {
			return err
		}
		q.nativeNotices = true
		q.link = link
		run, cancel := context.WithTimeout(ctx, 2*time.Minute)
		notices, err := runBrushMaintenance(run, db, q)
		cancel()
		if err != nil {
			failed = err
			slog.Warn("刷流任务维护中断", "task", q.TaskID)
			continue
		}
		for _, n := range notices {
			if n.Action == "pending" {
				slog.Warn("刷流删除结果等待核对", "task", q.TaskID, "id", n.ID)
			}
		}
	}
	return failed
}
