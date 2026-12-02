package httpserver

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func TestSiteDisplayMetadataFromOldDatabaseAndCatalog(t *testing.T) {
	dir := t.TempDir()
	cat := filepath.Join(dir, "sites.bin")
	catalog := `{"indexer":[],"conf":{"www.fixture.invalid:8080":{"FREE":["a"],"2XFREE":[],"HR":"rule"}}}`
	if err := os.WriteFile(cat, []byte(base64.StdEncoding.EncodeToString([]byte(catalog))), 0600); err != nil {
		t.Fatal(err)
	}
	noNetwork := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected outbound request: %s", r.URL.Host)
		return nil, nil
	})
	mixed, _, token := nativeSiteFixtureAt(t, dir, noNetwork, cat)
	path := filepath.Join(dir, "config.yaml")
	pure, err := newHandler(config.Config{ApplicationConfigPath: path, DisableLegacy: true, SiteCatalogPath: cat}, noNetwork)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO SITE_FAVICON(SITE,FAVICON) VALUES ('A','data:image/ico;base64,eA=='),('Old URL','https://icons.invalid/favicon.ico'),('Null',NULL)"); err != nil {
		t.Fatal(err)
	}
	same := func(w *httptest.ResponseRecorder, want map[string]any) {
		t.Helper()
		var got map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%d %s, want %v", w.Code, w.Body.String(), want)
		}
	}
	for _, h := range []http.Handler{mixed, pure} {
		for _, suffix := range []string{"check", "favicon"} {
			if w := performFormRequest(h, "/api/v1/site/"+suffix, "", nil); w.Code != 401 {
				t.Fatal(w.Code)
			}
			if w := performFormRequest(h, "/api/v1/site/"+suffix, token, nil); w.Code != 400 {
				t.Fatal(w.Code)
			}
		}
		for _, tc := range []struct {
			action, suffix, field, value string
			fields                       map[string]any
		}{
			{"get_site_favicon", "favicon", "name", "A", map[string]any{"icon": "data:image/ico;base64,eA=="}},
			{"get_site_favicon", "favicon", "name", "missing", map[string]any{"icon": nil}},
			{"get_site_favicon", "favicon", "name", "", map[string]any{"icon": map[string]any{"A": "data:image/ico;base64,eA==", "Old URL": "https://icons.invalid/favicon.ico", "Null": nil}}},
			{"check_site_attr", "check", "url", "http://fixture.invalid:8080/path?token=private", map[string]any{"site_free": true, "site_2xfree": false, "site_hr": true}},
			{"check_site_attr", "check", "url", "www.fixture.invalid:8080", map[string]any{"site_free": true, "site_2xfree": false, "site_hr": true}},
			{"check_site_attr", "check", "url", "https://fixture.invalid", map[string]any{"site_free": false, "site_2xfree": false, "site_hr": false}},
		} {
			w := performFormRequest(h, "/api/v1/site/"+tc.suffix, token, url.Values{tc.field: {tc.value}})
			same(w, map[string]any{"code": float64(0), "success": true, "message": "", "data": tc.fields})
			payload := map[string]string{tc.field: tc.value}
			cmd, _ := json.Marshal(map[string]any{"cmd": tc.action, "data": payload})
			tc.fields["code"] = float64(0)
			same(nativeJSONRequest(h, "POST", "/do", token, string(cmd)), tc.fields)
			in, _ := json.Marshal(payload)
			var out bytes.Buffer
			if err := StatisticsReadCommand(t.Context(), path, cat, tc.action, bytes.NewReader(in), &out); err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if json.Unmarshal(out.Bytes(), &got) != nil || !reflect.DeepEqual(got, tc.fields) {
				t.Fatal(out.String())
			}
		}
	}
	if _, err := db.Exec("UPDATE SITE_FAVICON SET FAVICON='new' WHERE SITE='A'"); err != nil {
		t.Fatal(err)
	}
	w := performFormRequest(pure, "/api/v1/site/favicon", token, url.Values{"name": {"A"}})
	if !strings.Contains(w.Body.String(), `"icon":"new"`) {
		t.Fatal(w.Body.String())
	}
	if err := os.WriteFile(cat, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if w := performFormRequest(pure, "/api/v1/site/check", token, url.Values{"url": {"fixture.invalid"}}); w.Code != 503 {
		t.Fatal(w.Body.String())
	}
}
