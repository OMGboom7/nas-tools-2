package httpserver

import (
	"context"
	"database/sql"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/brush"
	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
)

type brushClient interface {
	BrushTasks(context.Context, []string) ([]brush.Task, error)
	LimitBrushTask(context.Context, string) error
	RemoveBrushTasks(context.Context, []string) error
}

type brushNotice struct {
	brush.Task
	brushDecision
	Client string
}

func runBrushMaintenance(ctx context.Context, db *sql.DB, q brushAccountingRequest) ([]brushNotice, error) {
	// Only the task and configured downloader come from the scheduler.
	if len(q.Items) != 0 || len(q.Absent) != 0 || q.Token != "" {
		return nil, errBrushDetail
	}
	res, err := accountBrushScan(ctx, db, "begin", q)
	if err != nil {
		return nil, err
	}
	start := res.(brushScanStart)
	if len(start.IDs) == 0 {
		return []brushNotice{}, nil
	}
	var item downloaderconfig.Downloader
	err = db.QueryRowContext(ctx, "SELECT TYPE,CONFIG,COALESCE(NAME,'') FROM DOWNLOADER WHERE ID=? AND ENABLED=1", q.Downloader).Scan(&item.Type, &item.Config, &item.Name)
	if err != nil {
		return nil, err
	}
	if bus.Hash(item.Type+":"+item.Config) != start.clientDigest {
		return nil, errBrushDetail
	}
	service := downloadService{client: http.DefaultClient}
	var client brushClient
	switch item.Type {
	case "qbittorrent":
		client, err = service.qbProfileClient(item)
	case "transmission":
		client, err = service.profileClient(item)
	default:
		return nil, errBrushDetail
	}
	if err != nil {
		return nil, err
	}
	return executeBrushMaintenance(ctx, db, q, start, client, item.Name)
}

func brushSnapshot(ctx context.Context, c brushClient, ids []string) (map[string]brush.Task, error) {
	out := map[string]brush.Task{}
	// Bound each qBittorrent hashes query to a conventional request-line length.
	for chunk := range slices.Chunk(ids, 64) {
		items, err := c.BrushTasks(ctx, chunk)
		if err != nil {
			return nil, err
		}
		for _, t := range items {
			if _, seen := out[t.ID]; seen || !slices.Contains(chunk, t.ID) {
				return nil, errBrushDetail
			}
			out[t.ID] = t
		}
	}
	return out, nil
}

func executeBrushMaintenance(ctx context.Context, db *sql.DB, q brushAccountingRequest, start brushScanStart, c brushClient, name string) ([]brushNotice, error) {
	q.Token = start.Token
	observed, err := brushSnapshot(ctx, c, start.IDs)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	age := func(stamp int64) int64 {
		if stamp <= 0 {
			return 0
		}
		return now - stamp
	}
	for _, id := range start.IDs {
		t, ok := observed[id]
		if !ok {
			q.Absent = append(q.Absent, id)
			continue
		}
		if !t.Active {
			continue
		}
		seconds := age(t.Added)
		avg := t.Uploaded
		if seconds != 0 {
			avg /= seconds
		}
		// Format the binary float with decimal ties-to-even just as Python round(x,2).
		ratio, _ := strconv.ParseFloat(strconv.FormatFloat(t.Ratio, 'f', 2, 64), 64)
		if math.IsInf(ratio, 0) || math.IsNaN(ratio) {
			return nil, errBrushDetail
		}
		q.Items = append(q.Items, brushObservation{ID: id, Completed: t.Completed, SeedSeconds: age(t.Finished), AgeSeconds: seconds, InactiveSeconds: age(t.LastActive), AverageUpload: avg, Uploaded: t.Uploaded, Downloaded: t.Downloaded, Size: t.Size, Ratio: ratio})
	}
	res, err := accountBrushScan(ctx, db, "plan", q)
	if err != nil {
		return nil, err
	}
	decisions := res.(map[string]brushDecision)
	notices := []brushNotice{}
	q.notices = make(map[string]brushNotice)
	for _, id := range start.IDs {
		t := observed[id]
		d := decisions[id]
		q.notices[id] = brushNotice{t, d, name}
		if d.Action == "pending" {
			notices = append(notices, brushNotice{t, d, name})
		}
		if d.Action == "throttle" && !t.Limited {
			op := "check"
			q.limitID = id
			if q.nativeNotices {
				op = "limit-intent"
			}
			if _, err = accountBrushScan(ctx, db, op, q); err != nil {
				return nil, err
			}
			if err = c.LimitBrushTask(ctx, id); err != nil {
				return nil, err
			}
			notices = append(notices, brushNotice{t, d, name})
		}
		if d.Action == "throttle" && q.nativeNotices {
			q.limitID = id
			if _, err = accountBrushScan(ctx, db, "limited", q); err != nil {
				return nil, err
			}
		}
	}
	res, err = accountBrushScan(ctx, db, "issue", q)
	if err != nil {
		return nil, err
	}
	approved := res.([]string)
	if len(approved) > 0 {
		if err = c.RemoveBrushTasks(ctx, approved); err != nil {
			return nil, err
		}
		// Some downloaders acknowledge the request before the task disappears.
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
		remaining, err := brushSnapshot(ctx, c, approved)
		if err != nil {
			return nil, err
		}
		for _, id := range approved {
			if _, ok := remaining[id]; !ok {
				q.Absent = append(q.Absent, id)
				notices = append(notices, brushNotice{observed[id], decisions[id], name})
			}
		}
	}
	_, err = accountBrushScan(ctx, db, "finish", q)
	return notices, err
}
