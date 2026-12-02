package httpserver

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/0xforee/nas-tools/backend/internal/database"
)

func TestSubscriptionCalendarFromLegacyClients(t *testing.T) {
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var content string
		switch r.URL.Path {
		case "/3/movie/10":
			content = `{"id":10,"title":"日历,测试","release_date":"2026-12-04","poster_path":"/film.jpg","vote_average":8.5}`
		case "/3/tv/20/season/1":
			content = `{"id":78,"season_number":1,"air_date":"2026-02-01","episodes":[{"episode_number":3,"air_date":"2026-12-05","vote_average":0},{"episode_number":4,"air_date":null}]}`
		case "/3/tv/20":
			content = `{"id":20,"name":"剧集","poster_path":"/show.jpg"}`
		case "/api/v2/tv/30":
			content = `{"id":"30","title":"豆瓣剧","pubdate":["2026-12-06(中国大陆)"],"rating":{"value":7.5},"cover_url":"https://img1.doubanio.com/cover.jpg"}`
		default:
			t.Errorf("unexpected request to %s %s", r.URL.Host, r.URL.Path)
			return nil, io.EOF
		}
		return jsonResponse(r, content), nil
	})
	h, token, path := nativeServicesFixture(t, "", nil, transport)
	cfg := filepath.Join(filepath.Dir(path), "config.yaml")
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	b = []byte(strings.Replace(string(b), "app:\n", "app:\n  rmt_tmdbkey: fixture\n", 1))
	b = []byte(strings.Replace(string(b), "  api_key: native-services-secret", "  check_apikey: true\n  api_key: fixture.key.test", 1))
	if err = os.WriteFile(cfg, b, 0600); err != nil {
		t.Fatal(err)
	}
	if err = database.PrepareApplicationDatabases(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO RSS_MOVIES (ID,NAME,TMDBID,NOTE,DESC) VALUES(1,'stored film','10','{"release_date":"2026-12-04","vote":8.5,"poster":"/film"}','classic overview');
 INSERT INTO RSS_TVS (ID,NAME,TMDBID,SEASON,DESC,TOTAL,LACK) VALUES(1,'同名','20','S01','{"over_edition":"Y","total":12,"current":3}',12,9);
 INSERT INTO CONFIG_USER_RSS (ID,MEDIAINFOS) VALUES(3,'[{"id":"20","season":1,"name":"duplicate"},{"id":"DB:30","season":2,"name":"custom","extra":"private"}]');`)
	if err != nil {
		t.Fatal(err)
	}
	form := func(path string, fields url.Values) map[string]any {
		return decodeCacheReply(t, performFormRequest(h, "/api/v1/subscribe/"+path, token, fields), 200)
	}
	mov := form("info", url.Values{"type": {"MOV"}, "rssid": {"1"}})["data"].(map[string]any)["detail"].(map[string]any)
	if mov["name"] != "stored film" || mov["vote"] != 8.5 || mov["release_date"] != "2026-12-04" || mov["overview"] != "classic overview" {
		t.Fatal(mov)
	}
	tv := form("info", url.Values{"type": {"TV"}, "rssid": {"1"}})["data"].(map[string]any)["detail"].(map[string]any)
	if tv["total_ep"] != 12.0 || tv["current_ep"] != 3.0 || tv["over_edition"] != true || tv["season"] != "S01" {
		t.Fatal(tv)
	}
	if form("info", url.Values{"type": {"MOV"}, "rssid": {"99"}})["success"] != false {
		t.Fatal("missing id accepted")
	}
	if form("movie/date", url.Values{"id": {"10"}})["data"].(map[string]any)["start"] != "2026-12-04" {
		t.Fatal("missing movie date")
	}
	dates := form("tv/date", url.Values{"id": {"20"}, "season": {"1"}, "name": {"同名"}})["data"].(map[string]any)["events"].([]any)
	event := dates[0].(map[string]any)
	if len(dates) != 2 || event["title"] != "同名 第3集" || event["poster"] != "https://image.tmdb.org/t/p/w500/show.jpg" || event["vote_average"] != "无" || dates[1].(map[string]any)["start"] != nil {
		t.Fatal(dates)
	}
	cmd := func(name string, fields map[string]any) map[string]any {
		payload, _ := json.Marshal(map[string]any{"cmd": name, "data": fields})
		return decodeCacheReply(t, nativeJSONRequest(h, "POST", "/do", token, string(payload)), 200)
	}
	sources := cmd(tvSources, nil)["result"].([]any)
	if len(sources) != 2 || sources[0].(map[string]any)["rssid"] != 1.0 || strings.Contains(text(sources), "private") {
		t.Fatal(sources)
	}
	if cmd(subDetail, map[string]any{"rsstype": "电影", "rssid": 1})["detail"].(map[string]any)["name"] != "stored film" {
		t.Fatal("legacy detail command")
	}
	if out := cmd(calendarEvents, nil); out["unavailable"] != 0.0 || len(out["result"].([]any)) != 4 {
		t.Fatal(out)
	}
	for _, op := range []string{"movie/date", "tv/date", "info"} {
		if r := performFormRequest(h, "/api/v1/subscribe/"+op, "invalid", nil); r.Code != 401 {
			t.Fatal(op, r.Code)
		}
	}
	for path, fields := range map[string]url.Values{
		"movie/date": {}, "tv/date": {"id": {"20"}, "season": {"not-an-integer"}}, "info": {"rssid": {"1"}},
	} {
		if r := performFormRequest(h, "/api/v1/subscribe/"+path, token, fields); r.Code != 400 {
			t.Fatal(path, r.Code)
		}
	}
	get := func(key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/ical?remind=1", nil)
		r.Header.Set("Authorization", key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := get(""); w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := get("Bearer fixture.key.test"); w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "text/calendar") || strings.Count(w.Body.String(), "BEGIN:VEVENT") != 3 || strings.Count(w.Body.String(), "TRIGGER:PT30M") != 3 || !strings.Contains(w.Body.String(), "日历\\,测试") || !strings.Contains(w.Body.String(), "20261206T080000") {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := os.WriteFile(cfg, []byte(strings.Replace(string(b), "check_apikey: true", "check_apikey: false", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if w := get(""); w.Code != 200 || !strings.Contains(w.Body.String(), "BEGIN:VCALENDAR") {
		t.Fatal(w.Code, w.Body.String())
	}

}
func TestSubscriptionCalendarFoldAndEscape(t *testing.T) {
	var b strings.Builder
	calendarLine(&b, "SUMMARY:"+calendarText(strings.Repeat("测试", 32)+"\r\nBEGIN:VALARM,;\\"))
	for _, line := range strings.Split(b.String(), "\r\n") {
		if len(line) > 75 || !utf8.ValidString(line) || strings.HasPrefix(line, "BEGIN:") {
			t.Fatal(line)
		}
	}
	if !strings.Contains(strings.ReplaceAll(b.String(), "\r\n ", ""), `\nBEGIN:VALARM\,\;\\`) {
		t.Fatal(b.String())
	}
}
