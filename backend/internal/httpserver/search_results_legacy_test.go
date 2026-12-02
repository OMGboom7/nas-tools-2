package httpserver

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func TestSavedSearchResultsOriginalRoutesAndFailures(t *testing.T) {
	dir := t.TempDir()
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected upstream %s", r.URL)
		return nil, nil
	})
	mixed, _, token := nativeSiteFixtureAt(t, dir, transport)
	pure, err := newHandler(config.Config{ApplicationConfigPath: filepath.Join(dir, "config.yaml"), DisableLegacy: true}, transport)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO SEARCH_RESULT_INFO (ID,TITLE,TYPE,YEAR,TMDBID,ENCLOSURE) VALUES (42,'Saved film','MOV','2026','8','https://fixture.invalid/item'); INSERT INTO RSS_MOVIES(ID,NAME,TMDBID) VALUES(7,'alternate','8')`); err != nil {
		t.Fatal(err)
	}
	for _, h := range []http.Handler{mixed, pure} {
		for _, path := range []string{"/do", "/api/v1/search/result"} {
			for _, invalid := range []string{"", "forged"} {
				w := nativeJSONRequest(h, "POST", path, invalid, `{"cmd":"get_search_result"}`)
				if w.Code != 401 || strings.Contains(w.Body.String(), "fixture.invalid") {
					t.Fatal(w.Code, w.Body.String())
				}
			}
			w := nativeJSONRequest(h, "POST", path, token, `{"cmd":"get_search_result"}`)
			var result map[string]any
			if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &result) != nil || result["code"] != float64(0) {
				t.Fatal(w.Code, w.Body.String())
			}
			if path != "/do" {
				if result["success"] != true || result["message"] != "" {
					t.Fatal(result)
				}
				result = result["data"].(map[string]any)
				if _, ok := result["code"]; ok {
					t.Fatal(result)
				}
			}
			if result["total"] != float64(1) || !strings.Contains(w.Body.String(), `"rssid":7`) || !strings.Contains(w.Body.String(), `"id":42`) {
				t.Fatal(w.Body.String())
			}
		}
	}
	if _, err := db.Exec("ALTER TABLE SEARCH_RESULT_INFO RENAME TO unavailable"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/search/result", "/do"} {
		w := nativeJSONRequest(pure, "POST", path, token, `{"cmd":"get_search_result"}`)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"code":-1`) || !strings.Contains(w.Body.String(), `"result":{}`) || !strings.Contains(w.Body.String(), "搜索结果暂不可用") {
			t.Fatal(w.Body.String())
		}
	}
}
