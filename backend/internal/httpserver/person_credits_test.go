package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func TestPersonCreditsClients(t *testing.T) {
	const movie = `{"id":9,"media_type":"movie","title":"Film","release_date":"2019-11","vote_average":8.35,"poster_path":"/a.jpg"}`
	const show = `{"id":9,"media_type":"tv","name":"Show","first_air_date":"2020","overview":"Story"}`
	reply := `{"id":7,"cast":[` + strings.Repeat(movie+",", 20) + show + `],"crew":[{"id":333}]}`
	var paths []string
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Host != "tmdb.test" || q.Get("page") != "" || q.Get("language") != "zh" || q.Get("api_key") != "test-key" || q.Get("include_adult") != "false" {
			t.Fatalf("unexpected TMDB request %s", r.URL)
		}
		paths = append(paths, r.URL.Path)
		return jsonResponse(r, reply), nil
	})
	mixed, token, db := nativeServicesFixture(t, "", nil, transport)
	path := filepath.Join(filepath.Dir(db), "config.yaml")
	if err := config.NewStore(path).Update(map[string]any{"app.rmt_tmdbkey": "test-key", "app.tmdb_domain": "tmdb.test", "app.tmdb_image_url": "https://poster.test"}); err != nil {
		t.Fatal(err)
	}
	pure, err := newHandler(config.Config{DisableLegacy: true, ApplicationConfigPath: path}, transport)
	if err != nil {
		t.Fatal(err)
	}
	check := func(w *httptest.ResponseRecorder, code int, fragment string) {
		t.Helper()
		if w.Code != code || !strings.Contains(w.Body.String(), fragment) {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}
	for _, h := range []http.Handler{mixed, pure} {
		paths = nil
		check(nativeJSONRequest(h, "GET", "/api/v1/media/people/7/credits?page=2", "", ""), 401, "")
		check(performFormRequest(h, "/api/v1/media/person", token, url.Values{"type": {"MOV"}}), 200, `"success":false`)
		check(performFormRequest(h, "/api/v1/media/person", token, url.Values{}), 400, "")
		check(nativeJSONRequest(h, "POST", "/do", token, `{"cmd":"person_medias","data":{}}`), 200, "未指定演员ID")
		check(nativeJSONRequest(h, "GET", "/api/v1/media/people/7/credits?page=0", token, ""), 400, "")
		if len(paths) != 0 {
			t.Fatal(paths)
		}
		w := performFormRequest(h, "/api/v1/media/person", token, url.Values{"type": {"MOV"}, "personid": {"7"}, "page": {"0"}})
		var form struct {
			Success bool
			Data    struct{ Data []personCredit }
		}
		if err := json.Unmarshal(w.Body.Bytes(), &form); err != nil || !form.Success || len(form.Data.Data) != 20 {
			t.Fatal(w.Body.String())
		}
		for _, c := range form.Data.Data {
			if *c.ID != 9 || *c.OriginalID != 9 || *c.TMDBID != 9 || *c.Title != "Film" || c.MediaType != "电影" || c.Type != "MOV" || c.Year != "2019" || c.Vote[0] != 8.3 || c.Image != "https://poster.test/t/p/w500/a.jpg" || c.Overview != nil {
				t.Fatal(c)
			}
		}
		w = nativeJSONRequest(h, "POST", "/do", token, `{"cmd":"person_medias","data":{"personid":7,"type":"TV","page":"2"}}`)
		check(w, 200, `"data":[{`)
		check(w, 200, `"title":"Show"`)
		check(w, 200, `"vote":[0]`)
		w = nativeJSONRequest(h, "GET", "/api/v1/media/people/7/credits?page=2", token, "")
		var native struct{ Data personCreditsPage }
		if err := json.Unmarshal(w.Body.Bytes(), &native); err != nil || native.Data.Total != 21 || len(native.Data.Items) != 1 || native.Data.Items[0].Type != "TV" || native.Data.Items[0].Year != "2020" || *native.Data.Items[0].Overview != "Story" {
			t.Fatal(w.Body.String())
		}
		check(nativeJSONRequest(h, "GET", "/api/v1/media/people/7/credits?page=9223372036854775807", token, ""), 200, `"items":[]`)
		if strings.Join(paths, ",") != "/3/person/7/movie_credits,/3/person/7/tv_credits,/3/person/7/combined_credits,/3/person/7/combined_credits" {
			t.Fatal(paths)
		}
	}
	reply = `{"id":8,"cast":[]}`
	check(nativeJSONRequest(pure, "GET", "/api/v1/media/people/7/credits", token, ""), 502, "")
	check(nativeJSONRequest(pure, "POST", "/do", token, `{"cmd":"person_medias","data":{"personid":7}}`), 200, `"data":[]`)
}
