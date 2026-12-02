package transmission

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestRemovalInventoryTwoRPCDialects(t *testing.T) {
	for _, modern := range []bool{false, true} {
		key := func(old, new string) string {
			if modern {
				return new
			}
			return old
		}
		t.Run(key("legacy", "modern"), func(t *testing.T) {
			id := strings.Repeat("b", 40)
			c, err := New("tr.fixture", "", "", "", transportFunc(func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("X-Transmission-Session-Id") == "" {
					out := reply(409, "")
					out.Header.Set("X-Transmission-Session-Id", "fixture")
					if modern {
						out.Header.Set("X-Transmission-Rpc-Version", "6.0.0")
					}
					return out, nil
				}
				var rpc struct {
					Method            string
					Params, Arguments map[string]any
				}
				if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
					t.Fatal(err)
				}
				var result map[string]any
				switch rpc.Method {
				case key("session-get", "session_get"):
					result = map[string]any{"version": "4.0.6", key("rpc-version", "rpc_version"): 17}
				case key("torrent-get", "torrent_get"):
					fields := rpc.Arguments
					if modern {
						fields = rpc.Params
					}
					row := map[string]any{"name": "Test", key("hashString", "hash_string"): id, "status": 6, key("addedDate", "added_date"): 100, key("doneDate", "done_date"): 200, key("totalSize", "total_size"): 300, key("uploadRatio", "upload_ratio"): 1.5, key("downloadDir", "download_dir"): "/fixture", "labels": []string{"NASTOOL"}, "trackers": []map[string]string{{"announce": "https://tracker.example.test/announce", "sitename": "fixture"}}, key("trackerStats", "tracker_stats"): []map[string]string{{key("lastAnnounceResult", "last_announce_result"): "tracker error"}}, key("errorString", "error_string"): ""}
					for _, f := range fields["fields"].([]any) {
						if _, ok := row[f.(string)]; !ok {
							t.Fatal(f)
						}
					}
					result = map[string]any{"torrents": []any{row}}
				default:
					t.Fatal(rpc.Method)
				}
				out := map[string]any{"result": "success", "arguments": result, "tag": 1}
				if modern {
					out = map[string]any{"jsonrpc": "2.0", "id": 1, "result": result}
				}
				body, e := json.Marshal(out)
				if e != nil {
					t.Fatal(e)
				}
				return reply(200, string(body)), nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			got, err := c.RemovalInventory(t.Context())
			if err != nil || len(got) != 1 || got[0].ID != id || got[0].Site != "fixture" || got[0].State != "seeding" || !slices.Contains(got[0].Errors, "tracker error") {
				t.Fatal(got, err)
			}
		})
	}
}
