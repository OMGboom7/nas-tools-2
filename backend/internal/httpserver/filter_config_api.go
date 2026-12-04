package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/filterconfig"
)

type filterConfigurationAPI struct {
	store          *filterconfig.Store
	authentication *nativeAuthentication
}

func (api filterConfigurationAPI) authorized(response http.ResponseWriter, request *http.Request) bool {
	claims, err := api.authentication.service.VerifyToken(request.Header.Get("Authorization"))
	if err != nil {
		writeAPIError(response, 401, 401, "登录状态无效或已过期")
		return false
	}
	if !api.authentication.service.IsAdministrator(claims.Username) {
		writeAPIError(response, 403, 403, "仅管理员可以管理过滤规则")
		return false
	}
	return true
}

func (api filterConfigurationAPI) serveHTTP(response http.ResponseWriter, request *http.Request) {
	if !api.authorized(response, request) {
		return
	}
	request.Body = http.MaxBytesReader(response, request.Body, 2<<20)
	if err := request.ParseForm(); err != nil {
		writeAPIError(response, 400, 400, "过滤规则参数格式错误")
		return
	}
	data, failure := api.execute(request.Context(), strings.TrimPrefix(request.URL.Path, "/api/v1/filterrule/"), request.Form)
	if failure != nil {
		writeAPIError(response, failure.status, failure.status, failure.message)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"code": 0, "success": true, "data": data})
}

type filterFailure struct {
	status  int
	message string
}

func (api filterConfigurationAPI) execute(ctx context.Context, action string, fields url.Values) (map[string]any, *filterFailure) {
	var err error
	parseID := func(key string, zero bool) (int64, bool) {
		id, err := strconv.ParseInt(strings.TrimSpace(fields.Get(key)), 10, 64)
		return id, err == nil && (id > 0 || zero && id == 0)
	}
	invalid := &filterFailure{400, "过滤规则参数不完整或格式错误"}

	data := map[string]any{}
	switch action {
	case "list":
		var groups, templates []filterconfig.GroupInfo
		groups, err = api.store.List(ctx)
		if err == nil {
			templates, err = filterconfig.Builtins(ctx)
		}
		data["ruleGroups"] = filterGroupRecords(groups, false)
		data["initRules"] = filterGroupRecords(templates, true)
	case "group/restore":
		values := fields["groupids"]
		if len(values) == 1 && strings.HasPrefix(strings.TrimSpace(values[0]), "[") {
			var decoded []any
			if json.Unmarshal([]byte(values[0]), &decoded) != nil {
				return nil, invalid
			}
			values = make([]string, 0, len(decoded))
			for _, value := range decoded {
				values = append(values, text(value))
			}
		}
		if len(values) == 0 || len(values) > 3 {
			return nil, invalid
		}
		ids := make([]int64, 0, len(values))
		for _, value := range values {
			id, parseErr := strconv.ParseInt(value, 10, 64)
			if parseErr != nil || id <= 0 {
				return nil, invalid
			}
			ids = append(ids, id)
		}
		// init_rulegroups was legacy client-supplied SQL. Only server templates are used.
		err = api.store.Restore(ctx, ids)
	case "rule/share":
		id, ok := parseID("id", false)
		if !ok {
			return nil, invalid
		}
		data["string"], err = api.store.Export(ctx, id)
	case "rule/import":
		data["id"], err = api.store.Import(ctx, fields.Get("content"))
	case "group/add":
		name, flag := strings.TrimSpace(fields.Get("name")), fields.Get("default")
		if name == "" || len(name) > 256 || flag != "Y" && flag != "N" {
			return nil, invalid
		}
		var id int64
		id, err = api.store.AddGroup(ctx, name, flag == "Y")
		data["id"] = id
	case "group/default":
		id, ok := parseID("id", true)
		if !ok {
			return nil, invalid
		}
		err = api.store.SetDefault(ctx, id)
	case "group/delete":
		id, ok := parseID("id", false)
		if !ok {
			return nil, invalid
		}
		err = api.store.DeleteGroup(ctx, id)
	case "rule/update":
		groupID, ok := parseID("group_id", false)
		if !ok {
			return nil, invalid
		}
		id := int64(0)
		if fields.Get("rule_id") != "" {
			id, ok = parseID("rule_id", true)
			if !ok {
				return nil, invalid
			}
		}
		name, priority := strings.TrimSpace(fields.Get("rule_name")), strings.TrimSpace(fields.Get("rule_pri"))
		if _, parseErr := strconv.Atoi(priority); name == "" || len(name) > 256 || parseErr != nil {
			return nil, invalid
		}
		id, err = api.store.SaveRule(ctx, filterconfig.Rule{ID: id, GroupID: groupID, Name: name, Priority: priority, Include: fields.Get("rule_include"), Exclude: fields.Get("rule_exclude"), Size: fields.Get("rule_sizelimit"), Free: fields.Get("rule_free")})
		data["id"] = id
	case "rule/delete":
		id, ok := parseID("id", false)
		if !ok {
			return nil, invalid
		}
		err = api.store.DeleteRule(ctx, id)
	case "rule/info":
		id, ok := parseID("ruleid", false)
		groupID, groupOK := parseID("groupid", false)
		if !ok || !groupOK {
			return nil, invalid
		}
		var rule filterconfig.Rule
		rule, err = api.store.Rule(ctx, groupID, id)
		info := map[string]any{}
		if errors.Is(err, filterconfig.ErrNotFound) {
			err = nil
		} else if err == nil {
			freeText := ""
			if rule.Free != "" {
				freeText = map[string]string{"1.0 1.0": "普通", "1.0 0.0": "免费", "2.0 0.0": "2X免费"}[rule.Free]
				if freeText == "" {
					freeText = "全部"
				}
			}
			info = map[string]any{"id": rule.ID, "group": strconv.FormatInt(rule.GroupID, 10), "name": rule.Name, "pri": rule.Priority, "include": rule.Include, "exclude": rule.Exclude, "size": rule.Size, "free": rule.Free, "free_text": freeText}
		}
		data["info"] = info
	default:
		return nil, &filterFailure{404, "接口不存在"}
	}
	if errors.Is(err, filterconfig.ErrInvalidTemplate) {
		return nil, invalid
	}
	if errors.Is(err, filterconfig.ErrTemplateConflict) {
		return nil, &filterFailure{409, "模板规则 ID 已被其他规则组占用，未修改任何规则"}
	}
	if errors.Is(err, filterconfig.ErrInvalidShare) || errors.Is(err, filterconfig.ErrEmptyGroup) {
		return nil, &filterFailure{400, "分享内容格式错误或规则组为空"}
	}
	if errors.Is(err, filterconfig.ErrNotFound) {
		return nil, &filterFailure{404, "过滤规则或规则组不存在"}
	}
	if err != nil {
		return nil, &filterFailure{500, "过滤规则数据库操作失败"}
	}
	return data, nil
}

func filterGroupRecords(groups []filterconfig.GroupInfo, template bool) []map[string]any {
	result := make([]map[string]any, 0, len(groups))
	lines := func(value string) []string {
		if value == "" {
			return []string{}
		}
		return strings.Split(value, "\n")
	}
	for _, group := range groups {
		rules := make([]map[string]any, 0, len(group.Rules))
		for _, rule := range group.Rules {
			freeText := ""
			if rule.Free != "" {
				freeText = map[string]string{"1.0 1.0": "普通", "1.0 0.0": "免费", "2.0 0.0": "2X免费"}[rule.Free]
				if freeText == "" {
					freeText = "全部"
				}
			}
			item := map[string]any{"id": rule.ID, "group": strconv.FormatInt(rule.GroupID, 10), "name": rule.Name, "pri": rule.Priority, "include": lines(rule.Include), "exclude": lines(rule.Exclude), "size": rule.Size, "free": rule.Free, "free_text": freeText}
			if template {
				item["include"], item["exclude"] = rule.Include, rule.Exclude
			}
			rules = append(rules, item)
		}
		flag := "N"
		if group.Group.Default {
			flag = "Y"
		}
		item := map[string]any{"id": group.Group.ID, "name": group.Group.Name, "default": flag, "note": group.Group.Note, "rules": rules}
		if template {
			item["sql"] = []string{}
		}
		result = append(result, item)
	}
	return result
}
