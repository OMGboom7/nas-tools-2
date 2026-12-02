package qbittorrent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/removalrule"
)

func (c *Client) RemovalInventory(ctx context.Context) ([]removalrule.Torrent, error) {
	if err := c.login(ctx); err != nil {
		return nil, err
	}
	raw, err := c.request(ctx, http.MethodGet, "torrents/info", nil)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Hash, Name, State       string
		Directory               string `json:"save_path"`
		Category, Tracker, Tags *string
		Added                   *int64 `json:"added_on"`
		Done                    *int64 `json:"completion_on"`
		Size, Uploaded          *int64
		Ratio                   *float64
	}
	if json.Unmarshal(raw, &rows) != nil || rows == nil {
		return nil, ErrResponse
	}
	out := make([]removalrule.Torrent, 0, len(rows))
	seen := map[string]bool{}
	for _, v := range rows {
		id := strings.ToLower(v.Hash)
		if !ValidHash(id) || seen[id] || v.Name == "" || v.State == "" || v.Directory == "" || v.Category == nil || v.Tracker == nil || v.Tags == nil || v.Added == nil || *v.Added <= 0 || v.Done == nil || v.Size == nil || *v.Size < 0 || v.Uploaded == nil || *v.Uploaded < 0 || v.Ratio == nil {
			return nil, ErrResponse
		}
		seen[id] = true
		tags := strings.Split(*v.Tags, ",")
		for i := range tags {
			tags[i] = strings.TrimSpace(tags[i])
		}
		host := ""
		if u, e := url.Parse(*v.Tracker); e == nil {
			parts := strings.Split(u.Hostname(), ".")
			if len(parts) > 1 {
				host = parts[len(parts)-2]
			} else {
				host = u.Hostname()
			}
		}
		out = append(out, removalrule.Torrent{ID: id, Name: v.Name, State: v.State, Directory: v.Directory, Category: *v.Category, Trackers: []string{*v.Tracker}, Site: host, Tags: tags, Added: *v.Added, Done: *v.Done, Size: *v.Size, Ratio: *v.Ratio, Uploaded: float64(*v.Uploaded)})
	}
	return out, nil
}
