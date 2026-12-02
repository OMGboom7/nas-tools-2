package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/crontab"
)

func brushRSSSchedule(raw string, loc *time.Location) (rssSchedule, error) {
	raw = strings.TrimSpace(raw)
	if crontab.IsDecimal(raw) {
		// APScheduler interprets a zero interval as one second.
		if strings.Trim(raw, "0") == "" {
			return rssSchedule{interval: time.Second}, nil
		}
	} else if strings.Count(raw, " ") != 4 {
		return rssSchedule{}, errors.New("invalid brush RSS interval")
	}
	return parseRSSSchedule(raw, loc)
}

type brushRSSOccurrence struct {
	TaskID   int64  `json:"taskID"`
	Rule     string `json:"rule"`
	Deadline int64  `json:"deadlineMillis"`
}

type brushRSSTimer struct {
	db       *sql.DB
	location *time.Location
	tasks    map[int64]rssScheduledTask
}

const brushRSSTimerSchema = `CREATE TABLE IF NOT EXISTS GO_BRUSH_RSS_TIMER(task INTEGER PRIMARY KEY,rule TEXT NOT NULL,last_due INTEGER NOT NULL);
CREATE TRIGGER IF NOT EXISTS go_brush_timer_deleted AFTER DELETE ON SITE_BRUSH_TASK BEGIN DELETE FROM GO_BRUSH_RSS_TIMER WHERE task=OLD.ID; END;
CREATE TRIGGER IF NOT EXISTS go_brush_timer_changed AFTER UPDATE OF STATE, INTEVAL ON SITE_BRUSH_TASK WHEN NEW.STATE IS NOT OLD.STATE OR NEW.INTEVAL IS NOT OLD.INTEVAL BEGIN DELETE FROM GO_BRUSH_RSS_TIMER WHERE task=OLD.ID; END;`

func (s *brushRSSTimer) tick(ctx context.Context, now time.Time, send func(brushRSSOccurrence) error) error {
	rows, err := s.db.QueryContext(ctx, "SELECT ID,INTEVAL FROM SITE_BRUSH_TASK WHERE STATE='Y' AND INTEVAL IS NOT NULL AND INTEVAL<>'' ORDER BY ID")
	if err != nil {
		return err
	}
	defer rows.Close()
	next := make(map[int64]rssScheduledTask)
	var due []brushRSSOccurrence
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return err
		}
		job, found := s.tasks[id]
		if !found || job.raw != raw {
			job = rssScheduledTask{raw: raw}
			job.schedule, err = brushRSSSchedule(raw, s.location)
			if err == nil {
				job.next = job.schedule.next(now)
			}
			if job.next.IsZero() {
				slog.Warn("刷流 RSS 周期无效", "task", id)
			}
		}
		if !job.next.IsZero() && !job.next.After(now) {
			at := job.next
			if interval := job.schedule.interval; interval > 0 {
				at = now.Add(-(now.Sub(at) % interval))
				job.next = at.Add(interval)
			} else {
				if now.Sub(at) > time.Second {
					at = job.schedule.next(now.Add(-time.Second - time.Nanosecond))
				}
				job.next = job.schedule.next(now)
			}
			if !at.IsZero() && !at.After(now) && now.Sub(at) <= time.Second {
				due = append(due, brushRSSOccurrence{id, raw, at.Add(time.Second).UnixMilli()})
			}
		}
		next[id] = job
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.tasks = next
	for _, occurrence := range due {
		// Two processes can see the same rule. Only one may dispatch a cron
		// instant, or an interval within one period of the last claimed instant.
		at := occurrence.Deadline - 1000
		gap := max(next[occurrence.TaskID].schedule.interval.Milliseconds(), 1)
		result, err := s.db.ExecContext(ctx, `INSERT INTO GO_BRUSH_RSS_TIMER(task,rule,last_due)
			SELECT ID,INTEVAL,? FROM SITE_BRUSH_TASK WHERE ID=? AND STATE='Y' AND INTEVAL=?
			ON CONFLICT(task) DO UPDATE SET rule=excluded.rule,last_due=excluded.last_due
			WHERE rule<>excluded.rule OR last_due<=excluded.last_due-?`, at, occurrence.TaskID, occurrence.Rule, gap)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count == 1 {
			if err := send(occurrence); err != nil {
				return err
			}
		}
	}
	return nil
}

func BrushRSSScheduleCommand(path string, lifetime io.Reader, out io.Writer) error {
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _, _ = io.Copy(io.Discard, lifetime); cancel() }()
	if os.Getenv("NASTOOL_BRUSH_MAINTENANCE_OWNER") != "go" {
		wait := startBrushSchedule(ctx, path, true)
		defer func() { cancel(); wait() }()
	}
	encoder := json.NewEncoder(out)
	return runBrushRSSTimer(ctx, path, func(o brushRSSOccurrence) error { return encoder.Encode(o) })
}

func runBrushRSSTimer(ctx context.Context, path string, send func(brushRSSOccurrence) error) error {
	dbPath := (config.Application{Path: path}).UserDatabasePath()
	db, err := (subscriptionService{databasePath: dbPath}).openNativeSubscriptionWriteDatabase()
	if err != nil {
		return err
	}
	defer db.Close()
	timer := brushRSSTimer{db: db, location: time.Local}
	wake := time.NewTimer(0)
	defer wake.Stop()
	ready, warned := false, false
	for {
		if !ready {
			_, err = db.ExecContext(ctx, brushRSSTimerSchema)
			ready = err == nil
		}
		var outputErr error
		if ready {
			err = timer.tick(ctx, time.Now(), func(o brushRSSOccurrence) error {
				outputErr = send(o)
				return outputErr
			})
		}
		if outputErr != nil {
			return outputErr
		}
		if err != nil && !warned && ctx.Err() == nil {
			slog.Warn("无法读取或登记刷流 RSS 定时任务，将重试")
		}
		warned = err != nil
		wait := 5 * time.Second
		if err == nil {
			for _, job := range timer.tasks {
				if !job.next.IsZero() {
					wait = min(wait, time.Until(job.next))
				}
			}
		}
		wake.Reset(wait)
		select {
		case <-ctx.Done():
			return nil
		case <-wake.C:
		}
	}
}
