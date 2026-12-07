package httpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

func TestSeerrApprovals(t *testing.T) {
	calls := 0
	h, token, db, path := refreshFixture(t, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Hostname() != "tmdb.test" {
			t.Fatal(r.URL)
		}
		switch r.URL.Path {
		case "/3/movie/70":
			return jsonResponse(r, `{"id":70,"title":"电影","release_date":"2024-01-01","vote_average":8.1,"poster_path":"/film.jpg"}`), nil
		case "/3/tv/80":
			return jsonResponse(r, `{"id":80,"name":"剧集","first_air_date":"2025-01-01","seasons":[{"season_number":0,"episode_count":1},{"season_number":1,"episode_count":6},{"season_number":2,"episode_count":8},{"season_number":3,"episode_count":9}]}`), nil
		default:
			t.Fatal(r.URL)
			return nil, nil
		}
	}))
	key := "fixture.key.only"
	if err := config.NewStore(path).Update(map[string]any{"security.api_key": key, "app.domain": "https://ui.test"}); err != nil {
		t.Fatal(err)
	}
	settings, err := systemconfig.Open(filepath.Join(filepath.Dir(path), "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	if err := settings.Set(t.Context(), "DefaultRssSettingTV", `{"pix":"4K"}`); err != nil {
		t.Fatal(err)
	}
	post := func(query, header, body string, status int) {
		t.Helper()
		w := nativeJSONRequest(h, "POST", "/subscribe"+query, header, body)
		if w.Code != status || status == 200 && w.Body.String() != "ok" {
			t.Fatalf("unexpected %d: %s", w.Code, w.Body.String())
		}
	}
	movie := `{"notification_type":"MEDIA_APPROVED","subject":"External Movie","media":{"media_type":"movie","tmdbId":"70"},"request":{"requestedBy_username":"fixture-user"}}`
	for _, wrong := range []string{"", token, "unrelated"} {
		post("", wrong, movie, 401)
	}
	post("", key, `{"notification_type":"MEDIA_PENDING"}`, 200)
	post("", key, `{bad`, 400)
	tv := func(s string) string {
		return fmt.Sprintf(`{"notification_type":"MEDIA_AUTO_APPROVED","subject":"External Show","media":{"media_type":"tv","tmdbId":80},"extra":[{"name":"Requested Seasons","value":%q}]}`, s)
	}
	post("", key, tv(""), 200)
	if calls != 0 {
		t.Fatal("invalid, ignored or empty events reached TMDB")
	}
	post("", "Bearer "+key, movie, 200)
	post("?apikey="+key, "", movie, 200)
	post("", key, tv("0, 1, 1"), 200)
	post("", key, tv("1, 2"), 200)
	post("", key, tv("3, 4"), 400)
	check := func(sql, want string) {
		t.Helper()
		var got string
		if err := db.QueryRow(sql).Scan(&got); err != nil || got != want {
			t.Fatalf("%s: %q vs %q (%v)", sql, got, want, err)
		}
	}
	check("SELECT COUNT(*) FROM RSS_MOVIES", "1")
	check("SELECT GROUP_CONCAT(SEASON || ':' || FILTER_PIX) FROM (SELECT * FROM RSS_TVS ORDER BY ID)", "S00:4K,S01:4K,S02:4K")
	check("SELECT COUNT(*) FROM GO_BUSINESS_EVENTS WHERE KIND='rss_added'", "4")
	var body, raw string
	if err := db.QueryRow("SELECT BODY,DATA FROM GO_BUSINESS_EVENTS e JOIN GO_BUSINESS_EVENT_DATA d ON e.ID=d.EVENT_ID WHERE REFERENCE LIKE 'seerr:MOV:%'").Scan(&body, &raw); err != nil {
		t.Fatal(err)
	}
	var data struct {
		Notice struct{ Image, Link string } `json:"classic_notice"`
	}
	if !strings.Contains(body, "评分：8.1，来自：第三方API请求，用户：fixture-user") || json.Unmarshal([]byte(raw), &data) != nil || !strings.HasSuffix(data.Notice.Image, "/film.jpg") || data.Notice.Link != "https://ui.test?next=movie_rss" {
		t.Fatal("notification mismatch", body, data.Notice)
	}
	if err := config.NewStore(path).Update(map[string]any{"security.api_key": "changed-key"}); err != nil {
		t.Fatal(err)
	}
	post("", key, movie, 401)
}
