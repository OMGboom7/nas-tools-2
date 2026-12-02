package transmission

import (
	"context"
	"encoding/json"
	"github.com/0xforee/nas-tools/backend/internal/brush"
	"math"
	"strconv"
	"strings"
)

func (c *Client) TransferRates(ctx context.Context) (int64, int64, error) {
	data, modern, err := c.transferRPC(ctx, "session-stats", "session_stats", map[string]any{}, map[string]any{})
	if err != nil {
		return 0, 0, err
	}
	up, down := "uploadSpeed", "downloadSpeed"
	if modern {
		up, down = "upload_speed", "download_speed"
	}
	var u, d int64
	if !transferField(data, up, &u) || !transferField(data, down, &d) || u < 0 || d < 0 {
		return 0, 0, ErrResponse
	}
	return u, d, nil
}

func (c *Client) BrushLabels(ctx context.Context) (all, downloading map[string][]string, err error) {
	old := map[string]any{"fields": []string{"hashString", "status", "labels"}}
	mod := map[string]any{"fields": []string{"hash_string", "status", "labels"}}
	data, modern, err := c.transferRPC(ctx, "torrent-get", "torrent_get", old, mod)
	if err != nil {
		return nil, nil, err
	}
	key := "hashString"
	if modern {
		key = "hash_string"
	}
	var rows []map[string]json.RawMessage
	if !transferField(data, "torrents", &rows) || rows == nil {
		return nil, nil, ErrResponse
	}
	all = map[string][]string{}
	downloading = map[string][]string{}
	for _, row := range rows {
		var id string
		var status int
		var labels []string
		if !transferField(row, key, &id) || !ValidHash(id) || !transferField(row, "status", &status) || status < 0 || status > 6 || !transferField(row, "labels", &labels) || labels == nil {
			return nil, nil, ErrResponse
		}
		id = strings.ToLower(id)
		if _, ok := all[id]; ok {
			return nil, nil, ErrResponse
		}
		all[id] = labels
		if status == 3 || status == 4 {
			downloading[id] = labels
		}
	}
	return all, downloading, nil
}

func (c *Client) BrushTasks(ctx context.Context, ids []string) ([]brush.Task, error) {
	wanted := map[string]bool{}
	for _, id := range ids {
		if !ValidHash(id) || wanted[id] {
			return nil, ErrConfiguration
		}
		wanted[id] = true
	}
	if len(ids) == 0 {
		return nil, ErrConfiguration
	}
	old := []string{"hashString", "name", "status", "addedDate", "doneDate", "activityDate", "totalSize", "percentDone", "uploadRatio", "downloadLimited", "downloadLimit", "uploadedEver"}
	mod := []string{"hash_string", "name", "status", "added_date", "done_date", "activity_date", "total_size", "percent_done", "upload_ratio", "download_limited", "download_limit", "uploaded_ever"}
	res, modern, err := c.transferRPC(ctx, "torrent-get", "torrent_get", map[string]any{"ids": ids, "fields": old}, map[string]any{"ids": ids, "fields": mod})
	if err != nil {
		return nil, err
	}
	keys := old
	if modern {
		keys = mod
	}
	var rows []map[string]json.RawMessage
	if !transferField(res, "torrents", &rows) || rows == nil {
		return nil, ErrResponse
	}
	out := make([]brush.Task, 0, len(rows))
	for _, r := range rows {
		var t brush.Task
		var status, limit int
		var progress float64
		var limited bool
		for i, ptr := range []any{&t.ID, &t.Name, &status, &t.Added, &t.Finished, &t.LastActive, &t.Size, &progress, &t.Ratio, &limited, &limit, &t.Uploaded} {
			if !transferField(r, keys[i], ptr) {
				return nil, ErrResponse
			}
		}
		if !wanted[t.ID] || status < 0 || status > 6 || t.Size < 0 || progress < 0 || progress > 1 || t.Uploaded < 0 || t.Name == "" {
			return nil, ErrResponse
		}
		delete(wanted, t.ID)
		t.Active = status >= 3
		t.Completed = status >= 5
		t.Limited = limited && limit == 1
		// transmission-rpc 6.0 rounds the percentage to two decimal places.
		percent, _ := strconv.ParseFloat(strconv.FormatFloat(100*progress, 'f', 2, 64), 64)
		if percent == 100 {
			t.Downloaded = t.Size
		} else {
			t.Downloaded = int64(float64(t.Size) * percent / 100)
		}
		// Transmission uses negative sentinel ratios when no ratio is available.
		// Read actual lifetime bytes for these tasks instead of inventing a ratio.
		if t.Ratio >= 0 {
			up := float64(t.Downloaded) * t.Ratio
			if up >= float64(math.MaxInt64) {
				return nil, ErrResponse
			}
			t.Uploaded = int64(up)
		}
		out = append(out, t)
	}
	return out, nil
}

func (c *Client) LimitBrushTask(ctx context.Context, id string) error {
	return c.organizationMutation(ctx, id, "torrent-set", "torrent_set", map[string]any{"downloadLimited": true, "downloadLimit": 1}, map[string]any{"download_limited": true, "download_limit": 1})
}

func (c *Client) RemoveBrushTasks(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return ErrConfiguration
	}
	for _, id := range ids {
		if !ValidHash(id) {
			return ErrConfiguration
		}
	}
	_, _, err := c.transferRPC(ctx, "torrent-remove", "torrent_remove", map[string]any{"ids": ids, "delete-local-data": true}, map[string]any{"ids": ids, "delete_local_data": true})
	return err
}
