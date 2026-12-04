package httpserver

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestClassicFilterPageSharesExistingGroupsWithREST(t *testing.T) {
	handler, _, token := nativeSiteFixture(t, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected backend request %s", r.URL)
		return nil, fmt.Errorf("offline")
	}))
	call := func(cmd, data string, wantCode int) map[string]any {
		t.Helper()
		r := nativeJSONRequest(handler, "POST", "/do", token, fmt.Sprintf(`{"cmd":%q,"data":%s}`, cmd, data))
		var out map[string]any
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &out) != nil || out["code"] != float64(wantCode) {
			t.Fatalf("%s: %d %.300s", cmd, r.Code, r.Body.String())
		}
		return out
	}
	for _, cmd := range []string{"get_filterrules", "add_filtergroup", "restore_filtergroup", "del_filterrule"} {
		if r := nativeJSONRequest(handler, "POST", "/do", "", fmt.Sprintf(`{"cmd":%q}`, cmd)); r.Code != 401 {
			t.Fatal(cmd, r.Code)
		}
	}
	performFormRequest(handler, "/api/v1/user/manage", token, url.Values{"oper": {"add"}, "name": {"viewer"}, "password": {"viewer-password"}, "pris": {""}})
	viewer := loginForTest(t, handler, "viewer", "viewer-password")
	if r := nativeJSONRequest(handler, "POST", "/do", viewer, `{"cmd":"get_filterrules"}`); r.Code != 403 {
		t.Fatal(r.Code)
	}
	call("add_filtergroup", `{"name":"Classic"}`, 0)
	call("set_default_filtergroup", `{"id":"3"}`, 0)
	call("add_filterrule", `{"group_id":3,"rule_name":"HD","rule_include":"HD\nWEB"}`, 0)
	detail := call("filterrule_detail", `{"groupid":"3","ruleid":1}`, 0)["info"].(map[string]any)
	if detail["include"] != "HD\nWEB" || detail["pri"] != "0" {
		t.Fatal(detail)
	}
	call("add_filterrule", `{"group_id":"3","rule_id":"1","rule_name":"HDR","rule_pri":"2"}`, 0)
	list := call("get_filterrules", "null", 0)
	groups := list["ruleGroups"].([]any)
	group := groups[len(groups)-1].(map[string]any)
	if group["default"] != "Y" || len(list["initRules"].([]any)) != 3 {
		t.Fatal(group)
	}
	shared := call("share_filtergroup", `{"id":3}`, 0)["string"].(string)
	call("import_filtergroup", fmt.Sprintf(`{"content":%q}`, shared), 0)
	call("import_filtergroup", `{"content":"invalid"}`, 1)
	// An old export can exceed the usual /do body limit.
	large := base64.StdEncoding.EncodeToString([]byte(`{"name":"Large","rules":[{"name":"one","include":"` + strings.Repeat("a", 265000) + `"}]}`))
	call("import_filtergroup", fmt.Sprintf(`{"content":%q}`, large), 0)
	call("set_default_filtergroup", `{"id":0}`, 0)
	call("del_filterrule", `{"id":"1"}`, 0)
	call("del_filtergroup", `{"id":3}`, 0)
	call("restore_filtergroup", `{"groupids":[1000,"1001"],"init_rulegroups":[{"id":1000,"sql":["obsolete template data"]}]}`, 0)
	call("restore_filtergroup", `{"groupids":[1000,"invalid"]}`, -1)
	rest := performFormRequest(handler, "/api/v1/filterrule/rule/info", token, url.Values{"groupid": {"1000"}, "ruleid": {"10000"}})
	if rest.Code != 200 || !strings.Contains(rest.Body.String(), "1080p特效-bluray") {
		t.Fatal(rest.Body.String())
	}
	if r := nativeJSONRequest(handler, "POST", "/do", token, fmt.Sprintf(`{"cmd":"test_connection","data":%q}`, large)); r.Code != 400 {
		t.Fatal("unrelated command body limit", r.Code)
	}
}
