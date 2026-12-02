package qbittorrent

import (
	"context"
	"encoding/json"
	"github.com/0xforee/nas-tools/backend/internal/brush"
	"net/http"
	"net/url"
	"strings"
)

// Ask qBittorrent to apply its own downloading filter across client versions.
func (c *Client) BrushLabels(ctx context.Context, downloading bool) (map[string][]string, error) {
	if err := c.login(ctx); err != nil {
		return nil, err
	}
	filter := "all"
	if downloading {
		filter = "downloading"
	}
	raw, err := c.request(ctx, http.MethodGet, "torrents/info?filter="+filter, nil)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Hash string
		Tags *string
	}
	if json.Unmarshal(raw, &rows) != nil || rows == nil {
		return nil, ErrResponse
	}
	result := map[string][]string{}
	for _, r := range rows {
		id := strings.ToLower(r.Hash)
		if _, ok := result[id]; ok || !ValidHash(id) || r.Tags == nil {
			return nil, ErrResponse
		}
		labels := strings.Split(*r.Tags, ",")
		for i := range labels {
			labels[i] = strings.TrimSpace(labels[i])
		}
		result[id] = labels
	}
	return result, nil
}

func (c *Client) BrushTasks(ctx context.Context, ids []string) ([]brush.Task, error) {
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !ValidHash(id) || wanted[id] {
			return nil, ErrConfiguration
		}
		wanted[id] = true
	}
	if len(ids) == 0 {
		return nil, ErrConfiguration
	}
	if err := c.login(ctx); err != nil {
		return nil, err
	}
	tasks := map[string]brush.Task{}
	for _, filter := range []string{"all", "completed", "downloading"} {
		query := url.Values{"filter": {filter}, "hashes": {strings.Join(ids, "|")}}
		body, err := c.request(ctx, http.MethodGet, "torrents/info?"+query.Encode(), nil)
		if err != nil {
			return nil, err
		}
		var rows []struct {
			Hash, Name           string
			Added                *int64 `json:"added_on"`
			Finished             *int64 `json:"completion_on"`
			Last                 *int64 `json:"last_activity"`
			Size                 *int64 `json:"total_size"`
			Limit                *int64 `json:"dl_limit"`
			Uploaded, Downloaded *int64
			Ratio                *float64
		}
		if json.Unmarshal(body, &rows) != nil || rows == nil {
			return nil, ErrResponse
		}
		for _, r := range rows {
			t, exists := tasks[r.Hash]
			if !wanted[r.Hash] {
				return nil, ErrResponse
			}
			if filter == "all" {
				if exists {
					return nil, ErrResponse
				}
				t = brush.Task{ID: r.Hash}
			} else {
				if !exists || t.Active {
					return nil, ErrResponse
				}
				if r.Name == "" || r.Added == nil || r.Finished == nil || r.Last == nil || r.Size == nil || r.Limit == nil || r.Uploaded == nil || r.Downloaded == nil || r.Ratio == nil || *r.Uploaded < 0 || *r.Downloaded < 0 || *r.Size < 0 {
					return nil, ErrResponse
				}
				t = brush.Task{ID: r.Hash, Name: r.Name, Active: true, Completed: filter == "completed", Limited: *r.Limit == 1, Added: *r.Added, Finished: *r.Finished, LastActive: *r.Last, Uploaded: *r.Uploaded, Downloaded: *r.Downloaded, Size: *r.Size, Ratio: *r.Ratio}
			}
			tasks[r.Hash] = t
		}
	}
	out := make([]brush.Task, 0, len(tasks))
	for _, id := range ids {
		if t, ok := tasks[id]; ok {
			out = append(out, t)
		}
	}
	return out, nil
}

func (c *Client) brushPost(ctx context.Context, operation string, form url.Values) error {
	if err := c.login(ctx); err != nil {
		return err
	}
	body, err := c.request(ctx, http.MethodPost, operation, form)
	if err == nil && strings.TrimSpace(string(body)) != "" && strings.TrimSpace(string(body)) != "Ok." {
		return ErrResponse
	}
	return err
}

func (c *Client) LimitBrushTask(ctx context.Context, id string) error {
	if !ValidHash(id) {
		return ErrConfiguration
	}
	return c.brushPost(ctx, "torrents/setDownloadLimit", url.Values{"hashes": {id}, "limit": {"1"}})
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
	return c.brushPost(ctx, "torrents/delete", url.Values{"hashes": {strings.Join(ids, "|")}, "deleteFiles": {"true"}})
}
