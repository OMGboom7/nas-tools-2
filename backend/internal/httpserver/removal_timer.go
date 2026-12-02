package httpserver

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/config"
)

const removalTimerSchema = `CREATE TABLE IF NOT EXISTS GO_AUTO_REMOVE_TIMER(TASK_ID INTEGER PRIMARY KEY,RULE TEXT NOT NULL,DUE INTEGER NOT NULL);
CREATE TRIGGER IF NOT EXISTS go_auto_remove_deleted AFTER DELETE ON TORRENT_REMOVE_TASK BEGIN DELETE FROM GO_AUTO_REMOVE_TIMER WHERE TASK_ID=OLD.ID; END;
CREATE TRIGGER IF NOT EXISTS go_auto_remove_changed AFTER UPDATE ON TORRENT_REMOVE_TASK BEGIN DELETE FROM GO_AUTO_REMOVE_TIMER WHERE TASK_ID=OLD.ID; END;`

// Reserve due occurrences in the same transaction as the rule snapshot. A late
// process skips missed intervals instead of replaying destructive schedules.
func dueRemovalTasks(ctx context.Context, db *sql.DB, now int64) ([]removalTask, error) {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	tasks, e := removalTasks(ctx, tx, 0)
	if e != nil {
		return nil, e
	}
	var due []removalTask
	for _, t := range tasks {
		if t.Enabled != 1 || t.Interval <= 0 || t.Interval > (math.MaxInt64-now)/60 || len(t.Config) == 0 {
			continue
		}
		hash, step := bus.Hash(t), t.Interval*60
		result, e := tx.ExecContext(ctx, `INSERT INTO GO_AUTO_REMOVE_TIMER VALUES(?,?,?) ON CONFLICT(TASK_ID) DO UPDATE SET RULE=excluded.RULE,DUE=excluded.DUE WHERE RULE<>excluded.RULE`, t.ID, hash, now+step)
		if e != nil {
			return nil, e
		}
		n, e := result.RowsAffected()
		if e != nil {
			return nil, e
		}
		if n == 1 {
			continue
		}
		var at int64
		if e = tx.QueryRowContext(ctx, "SELECT DUE FROM GO_AUTO_REMOVE_TIMER WHERE TASK_ID=?", t.ID).Scan(&at); e != nil {
			return nil, e
		}
		if at > now {
			continue
		}
		if _, e = tx.ExecContext(ctx, "UPDATE GO_AUTO_REMOVE_TIMER SET DUE=? WHERE TASK_ID=?", now+step-(now-at)%step, t.ID); e != nil {
			return nil, e
		}
		if now-at < step {
			due = append(due, t)
		}
	}
	return due, tx.Commit()
}
func runRemovalTimer(ctx context.Context, path string, transport http.RoundTripper, hybrid bool) error {
	dbPath := (config.Application{Path: path}).UserDatabasePath()
	db, e := (subscriptionService{databasePath: dbPath}).openNativeSubscriptionWriteDatabase()
	if e != nil {
		return e
	}
	defer db.Close()
	if _, e = db.ExecContext(ctx, removalTimerSchema); e != nil {
		return e
	}
	timer := time.NewTicker(2 * time.Second)
	defer timer.Stop()
	lastCheck := time.Time{}
	for {
		tasks, e := dueRemovalTasks(ctx, db, time.Now().Unix())
		if e != nil && ctx.Err() == nil {
			slog.Warn("自动删种任务周期读取失败")
		}
		for _, t := range tasks {
			_, err := removalRuntime(ctx, path, executeRemoval, map[string]any{"tid": strconv.FormatInt(t.ID, 10), "scheduled": bus.Hash(t)}, transport)
			if err != nil && ctx.Err() == nil {
				slog.Warn("自动删种任务未完成", "task", t.ID)
			}
		}
		if time.Since(lastCheck) >= 30*time.Second {
			lastCheck = time.Now()
			if err := recoverRemovalIntents(ctx, db, path, transport); err != nil && ctx.Err() == nil {
				slog.Warn("自动删种结果待核对")
			}
			if hybrid {
				if err := deliverScopedNotices(ctx, path, dbPath, (*bus.Store).PendingAutoRemovalNotices); err != nil && ctx.Err() == nil {
					slog.Warn("自动删种通知待投递")
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
	}
}

func startRemovalTimer(ctx context.Context, path string, transport http.RoundTripper) func() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			if err := runRemovalTimer(ctx, path, transport, false); err != nil && ctx.Err() == nil {
				slog.Warn("自动删种定时器将重试")
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}()
	return func() { <-done }
}

func RemovalTimerCommand(path string, lifetime io.Reader) error {
	release, e := backuprestore.HoldStartup(path)
	if e != nil {
		return e
	}
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _, _ = io.Copy(io.Discard, lifetime); cancel() }()
	return runRemovalTimer(ctx, path, http.DefaultTransport, true)
}
