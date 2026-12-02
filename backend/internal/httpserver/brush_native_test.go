package httpserver

import (
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/downloaderhelper"
)

func TestBrushNativeLocalMediaAndEventConsumers(t *testing.T) {
	f := newSubscriptionRunFixture(t)
	r := f.runner.brush
	c := brushScanCandidate{SiteName: "local fixture", Brush: brushDownloadRequest{TaskID: 1, Downloader: "8", Title: "测试剧 Fixture.Show.2026.S02E03-E04.1080p.WEB-DL", Size: 1024, Enclosure: "magnet:?fixture"}}
	media, info, err := r.identify(t.Context(), c)
	if err != nil || media.Type != "电视剧" || media.Category != "" || media.History != nil || info["year"] != "2026" || info["title"] != nil || info["tmdb_id"] != nil || info["cn_name"] != "测试剧" || info["en_name"] != "Fixture Show" || info["total_seasons"] != 1 || info["total_episodes"] != 2 {
		t.Fatal(media, info, err)
	}
	seasons := info["season"].([]int)
	episodes := info["episode"].([]int)
	if len(seasons) != 1 || seasons[0] != 2 || len(episodes) != 2 || episodes[0] != 3 || episodes[1] != 4 {
		t.Fatal(seasons, episodes)
	}
	numeric := c
	numeric.Brush.Title = "0007.mkv"
	m, number, err := r.identify(t.Context(), numeric)
	if err != nil || m.Type != "电视剧" || number["en_name"] != nil || len(number["episode"].([]int)) != 1 || number["episode"].([]int)[0] != 7 {
		t.Fatal(number, err)
	}
	eventHookEnableHTTP(t, f)
	if err := r.settings.Set(t.Context(), downloaderhelper.ControlKey, `{"revision":"fixture","download":true}`); err != nil {
		t.Fatal(err)
	}
	if err := brushSignal(t.Context(), f.db, "download.add", "brush-fixture", "brush:1", map[string]any{"media_info": info, "downloader_id": "8"}); err != nil {
		t.Fatal(err)
	}
	var client, show string
	if err := f.db.QueryRow("SELECT json_extract(data,'$.downloader_id') FROM GO_DOWNLOADER_HELPER_EVENTS WHERE kind='download.add'").Scan(&client); err != nil || client != "8" {
		t.Fatal(client, err)
	}
	if err := f.db.QueryRow("SELECT json_extract(DOCUMENT,'$.envelope.data.media_info.cn_name') FROM GO_EVENT_WEBHOOK_OUTBOX WHERE TYPE='download.add'").Scan(&show); err != nil || show != "测试剧" {
		t.Fatal(show, err)
	}
}

func TestBrushNativeManualRequiresAdministratorAndPositiveID(t *testing.T) {
	f := newSubscriptionRunFixture(t)
	for _, tc := range []struct {
		token, body string
		status      int
	}{
		{"", `{"id":1}`, 401}, {f.token, `{"id":"-1"}`, 400}, {f.token, `{"id":1.5}`, 400},
	} {
		res := nativeJSONRequest(f.handler, "POST", "/do", tc.token, `{"cmd":"run_brushtask","data":`+tc.body+`}`)
		if res.Code != tc.status {
			t.Fatal(res.Code, res.Body.String())
		}
	}
}
