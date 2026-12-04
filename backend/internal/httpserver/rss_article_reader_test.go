package httpserver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRSSArticleReaderClassicWorkerAndPage(t *testing.T) {
	var requests atomic.Int32
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/broken" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`<root xmlns:feed="urn:feed"><item><title>First</title><feed:size>2048</feed:size></item><item><title>Second</title><feed:size>4096</feed:size></item></root>`))
	}))
	defer feed.Close()
	h, admin, path := nativeServicesFixture(t, "", nil, http.DefaultTransport)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	addresses, _ := json.Marshal([]string{feed.URL + "/broken", feed.URL})
	format := `{"list":"//item","item":{"title":{"path":"title/text()"},"size":{"path":"size/text()","namespaces":"urn:feed"},"type":{"value":["movie"]}}}`
	if _, err = db.Exec(`INSERT INTO CONFIG_RSS_PARSER(ID,TYPE,FORMAT) VALUES(222,'XML',?)`, format); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO CONFIG_USER_RSS(ID,ADDRESS,PARSER,STATE,INTERVAL,USES) VALUES(155,?,'[222,222]','Y','60','D')`, string(addresses)); err != nil {
		t.Fatal(err)
	}
	run := func(interval string) string {
		t.Helper()
		var out bytes.Buffer
		err := RSSManagementCommand(context.Background(), filepath.Join(filepath.Dir(path), "config.yaml"), "worker-articles", strings.NewReader(`{"id":155,"interval":"`+interval+`"}`), &out)
		if err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if stale := run("90"); !strings.Contains(stale, `"skipped":true`) || requests.Load() != 0 {
		t.Fatal(stale, requests.Load())
	}
	raw := run("60")
	for _, want := range []string{`"size":"2048"`, `"size":"4096"`, `"address_index":2`, `"type":"movie"`, `"task":{`, `"interval":"60"`} {
		if !strings.Contains(raw, want) {
			t.Fatal(raw)
		}
	}
	if strings.Index(raw, "First") > strings.Index(raw, "Second") {
		t.Fatal(raw)
	}
	if got := performFormRequest(h, "/api/v1/user/manage", admin, url.Values{"oper": {"add"}, "name": {"reader"}, "password": {"fixture-pass"}, "pris": {""}}); got.Code != 200 {
		t.Fatal(got.Body.String())
	}
	reader := loginForTest(t, h, "reader", "fixture-pass")
	for _, cmd := range []string{"list_rss_articles", "rss_article_test"} {
		payload := `{"cmd":"` + cmd + `","data":{"id":155,"taskid":155,"title":"Fixture"}}`
		for token, status := range map[string]int{"": 401, reader: 403} {
			if got := nativeJSONRequest(h, "POST", "/do", token, payload); got.Code != status {
				t.Fatal(cmd, got.Code, got.Body.String())
			}
		}
	}
	if requests.Load() != 2 {
		t.Fatal(requests.Load())
	}
	preview := nativeJSONRequest(h, "POST", "/do", admin, `{"cmd":"list_rss_articles","data":{"id":155}}`)
	if preview.Code != 200 || !strings.Contains(preview.Body.String(), `"size":"4K"`) || !strings.Contains(preview.Body.String(), `"count":2`) {
		t.Fatal(preview.Code, preview.Body.String())
	}
	missing := nativeJSONRequest(h, "POST", "/do", admin, `{"cmd":"rss_article_test","data":{"taskid":155}}`)
	if missing.Code != 200 || !strings.Contains(missing.Body.String(), `"code":-1`) {
		t.Fatal(missing.Code, missing.Body.String())
	}
}
