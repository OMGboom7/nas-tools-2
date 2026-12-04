package httpserver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func TestServiceDiagnosticsClassicAndCommand(t *testing.T) {
	handler, token, db := nativeServicesFixture(t, "", nil, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "tmdb.test" {
			t.Fatalf("unexpected upstream %s", r.URL)
		}
		return jsonResponse(r, `{"results":[]}`), nil
	}))
	path := filepath.Join(filepath.Dir(db), "config.yaml")
	if err := config.NewStore(path).Update(map[string]any{"app.rmt_tmdbkey": "test", "app.tmdb_domain": "tmdb.test"}); err != nil {
		t.Fatal(err)
	}
	database, err := sql.Open("sqlite", db)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.Exec(`INSERT INTO CONFIG_FILTER_GROUP (ID,GROUP_NAME,IS_DEFAULT) VALUES (75,'Fixture','Y');
    INSERT INTO CONFIG_FILTER_RULES (ID,GROUP_ID,ROLE_NAME,PRIORITY,INCLUDE,EXCLUDE,SIZE_LIMIT) VALUES (77,75,'Test','7','HD','','1,3')`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ cmd, data, want string }{
		{"rule_test", `{"title":"Fixture.S01E01-E02","subtitle":"HD","size":4,"rulegroup":75}`, `{"code":0,"flag":true,"text":"匹配","order":7}`},
		{"rule_test", `{"title":"Fixture.S01E01-E02","subtitle":"HD","size":"4","rulegroup":"75"}`, `{"code":0,"flag":true,"text":"匹配","order":7}`},
		{"rule_test", `{"title":"Fixture","subtitle":"HD","size":4,"rulegroup":75}`, `{"code":0,"flag":false,"text":"未匹配","order":0}`},
		{"rule_test", `{"title":"Fixture","rulegroup":-1}`, `{"code":0,"flag":true,"text":"匹配","order":0}`},
		{"rule_test", `{"title":"Fixture","size":"NaN"}`, `{"code":-1,"msg":"invalid size"}`},
		{"name_test", `{"name":""}`, `{"code":-1}`},
		{"name_test", `{"name":[]}`, `{"code":-1,"msg":"诊断参数无效"}`},
	} {
		body := `{"cmd":"` + tc.cmd + `","data":` + tc.data + `}`
		r := nativeJSONRequest(handler, "POST", "/do", token, body)
		if r.Code != 200 {
			t.Fatal(tc.cmd, r.Code, r.Body.String())
		}
		var out bytes.Buffer
		if err := ServiceTestCommand(context.Background(), path, tc.cmd, "", strings.NewReader(tc.data), &out); err != nil {
			t.Fatal(err)
		}
		for _, raw := range []string{r.Body.String(), out.String()} {
			var got, want map[string]any
			if json.Unmarshal([]byte(raw), &got) != nil || json.Unmarshal([]byte(tc.want), &want) != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("%s %s: %s", tc.cmd, tc.data, raw)
			}
		}
		if r := nativeJSONRequest(handler, "POST", "/do", "", body); r.Code != 401 {
			t.Fatal(tc.cmd, r.Code)
		}
	}
	r := nativeJSONRequest(handler, "POST", "/do", token, `{"cmd":"name_test","data":{"name":"Fixture.2025" }}`)
	if r.Code != 200 || !strings.Contains(r.Body.String(), "无法识别") {
		t.Fatal(r.Code, r.Body.String())
	}
	r = nativeJSONRequest(handler, "GET", "/api/v1/service/rule/groups", token, "")
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"name":"Fixture"`) || strings.Contains(r.Body.String(), "SIZE_LIMIT") {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := nativeJSONRequest(handler, "GET", "/api/v1/service/rule/groups", "", ""); r.Code != 401 {
		t.Fatal(r.Code)
	}
}
