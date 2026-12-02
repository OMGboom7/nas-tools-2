package transmission

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/removalrule"
)

func (c *Client) RemovalInventory(ctx context.Context) ([]removalrule.Torrent, error) {
	old := []string{"hashString", "name", "status", "downloadDir", "addedDate", "doneDate", "totalSize", "uploadRatio", "labels", "trackers", "trackerStats", "errorString"}
	mod := []string{"hash_string", "name", "status", "download_dir", "added_date", "done_date", "total_size", "upload_ratio", "labels", "trackers", "tracker_stats", "error_string"}
	res, modern, err := c.transferRPC(ctx, "torrent-get", "torrent_get", map[string]any{"fields": old}, map[string]any{"fields": mod})
	if err != nil {
		return nil, err
	}
	var rows []map[string]json.RawMessage
	if !transferField(res, "torrents", &rows) || rows == nil {
		return nil, ErrResponse
	}
	keys, announce := old, "lastAnnounceResult"
	if modern {
		keys, announce = mod, "last_announce_result"
	}
	states := []string{"stopped", "check_pending", "checking", "download_pending", "downloading", "seed_pending", "seeding"}
	out := make([]removalrule.Torrent, 0, len(rows))
	seen := map[string]bool{}
	for _, row := range rows {
		var t removalrule.Torrent
		var status int
		var msg string
		var trackers, stats []map[string]json.RawMessage
		for i, p := range []any{&t.ID, &t.Name, &status, &t.Directory, &t.Added, &t.Done, &t.Size, &t.Ratio, &t.Tags, &trackers, &stats, &msg} {
			if !transferField(row, keys[i], p) {
				return nil, ErrResponse
			}
		}
		t.ID = strings.ToLower(t.ID)
		if !ValidHash(t.ID) || seen[t.ID] || t.Name == "" || t.Directory == "" || t.Size < 0 || t.Added <= 0 || status < 0 || status >= len(states) {
			return nil, ErrResponse
		}
		seen[t.ID] = true
		t.State = states[status]
		t.Errors = []string{msg}
		for i, tr := range trackers {
			var address string
			if !transferField(tr, "announce", &address) {
				return nil, ErrResponse
			}
			t.Trackers = append(t.Trackers, address)
			if i == 0 {
				transferField(tr, "sitename", &t.Site)
			}
		}
		for _, tr := range stats {
			var result string
			if !transferField(tr, announce, &result) {
				return nil, ErrResponse
			}
			t.Errors = append(t.Errors, result)
		}
		out = append(out, t)
	}
	return out, nil
}
