package httpserver

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
)

func parseSiteForm(response http.ResponseWriter, request *http.Request) bool {
	request.Body = http.MaxBytesReader(response, request.Body, 1<<20)
	if err := request.ParseForm(); err != nil {
		writeAPIError(response, http.StatusBadRequest, 400, "invalid site form")
		return false
	}
	return true
}

func (service siteService) listSiteForm(ctx context.Context, form url.Values, _ bool) (map[string]any, *siteFailure) {
	items, err := service.store.List(ctx)
	if err != nil {
		return nil, &siteFailure{500, "site list request failed"}
	}
	result := make([]any, 0, len(items))
	for _, item := range items {
		record, err := nativeSiteRecord(item)
		if err != nil {
			return nil, &siteFailure{500, "site list request failed"}
		}
		if form.Get("rss") == "1" && !truthy(record["rss_enable"]) || form.Get("brush") == "1" && !truthy(record["brush_enable"]) || form.Get("statistic") == "1" && !truthy(record["statistic_enable"]) {
			continue
		}
		if form.Get("basic") == "1" {
			result = append(result, map[string]any{"id": item.ID, "name": item.Name})
		} else {
			result = append(result, record)
		}
	}
	return map[string]any{"code": 0, "sites": result}, nil
}

func (service siteService) infoSiteForm(ctx context.Context, form url.Values, _ bool) (map[string]any, *siteFailure) {
	id, err := strconv.ParseInt(form.Get("id"), 10, 64)
	if err != nil || id < 1 {
		return nil, &siteFailure{400, "invalid site id"}
	}
	item, err := service.store.Get(ctx, id)
	if errors.Is(err, siteconfig.ErrNotFound) {
		return map[string]any{"code": 0, "site": map[string]any{}, "site_free": false, "site_2xfree": false, "site_hr": false}, nil
	}
	if err != nil {
		return nil, siteStoreFailure(err)
	}
	record, err := nativeSiteRecord(item)
	if err != nil {
		return nil, &siteFailure{500, "stored site attributes are invalid"}
	}
	fields, err := siteRuleFlags(service.catalogPath, item.SignURL)
	if err != nil {
		return nil, &siteFailure{503, "site capability catalog is unavailable"}
	}
	fields["code"], fields["site"] = 0, record
	return fields, nil
}

func (service siteService) updateSiteForm(ctx context.Context, form url.Values, classic bool) (map[string]any, *siteFailure) {
	item := siteconfig.Site{}
	if raw := form.Get("site_id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id < 1 {
			return nil, &siteFailure{400, "invalid site id"}
		}
		item, err = service.store.Get(ctx, id)
		if err != nil {
			return nil, siteStoreFailure(err)
		}
	}
	if failure := service.saveSiteForm(ctx, form, item, classic); failure != nil {
		return nil, failure
	}
	return map[string]any{"code": "200", "success": true}, nil
}

func (service siteService) saveSiteForm(ctx context.Context, form url.Values, item siteconfig.Site, classic bool) *siteFailure {
	previous := item
	if form.Has("site_name") {
		item.Name = strings.TrimSpace(form.Get("site_name"))
	}
	if item.Name == "" || len([]rune(item.Name)) > 80 {
		return &siteFailure{400, "site name is required"}
	}
	for _, field := range []struct {
		key   string
		value *string
	}{
		{"site_pri", &item.Priority}, {"site_rssurl", &item.RSSURL}, {"site_signurl", &item.SignURL},
		{"site_cookie", &item.Cookie}, {"site_api_key", &item.APIKey}, {"site_include", &item.Include},
	} {
		if form.Has(field.key) {
			*field.value = strings.TrimSpace(form.Get(field.key))
		}
	}
	if item.SignURL == "" && item.RSSURL == "" || item.SignURL != "" && !validSiteURL(item.SignURL) || item.RSSURL != "" && !validSiteURL(item.RSSURL) {
		return &siteFailure{400, "valid site address is required"}
	}
	if item.Priority != "" {
		priority, err := strconv.Atoi(item.Priority)
		if err != nil || priority < 0 || (!classic && priority > 50) {
			return &siteFailure{400, "invalid site priority"}
		}
	}
	if form.Has("site_note") {
		changes := map[string]json.RawMessage{}
		if raw := strings.TrimSpace(form.Get("site_note")); raw != "" && json.Unmarshal([]byte(raw), &changes) != nil {
			return &siteFailure{400, "invalid site attributes"}
		}
		stored := map[string]json.RawMessage{}
		if strings.TrimSpace(item.Note) != "" && strings.TrimSpace(item.Note) != "null" && json.Unmarshal([]byte(item.Note), &stored) != nil {
			return &siteFailure{500, "stored site attributes are invalid"}
		}
		for key, value := range changes {
			stored[key] = value
		}
		encoded, err := json.Marshal(stored)
		if err != nil {
			return &siteFailure{400, "invalid site attributes"}
		}
		item.Note = string(encoded)
	}
	if _, err := service.store.Save(ctx, item, &previous); err != nil {
		return siteStoreFailure(err)
	}
	return nil
}

func (service siteService) deleteSiteForm(ctx context.Context, form url.Values, _ bool) (map[string]any, *siteFailure) {
	id, err := strconv.ParseInt(form.Get("id"), 10, 64)
	if err != nil || id < 1 {
		return nil, &siteFailure{400, "invalid site id"}
	}
	if err := service.store.Delete(ctx, id); err != nil && !errors.Is(err, siteconfig.ErrNotFound) {
		return nil, siteStoreFailure(err)
	}
	return map[string]any{"code": true, "success": true}, nil
}

func (service siteService) testSiteForm(ctx context.Context, form url.Values, _ bool) (map[string]any, *siteFailure) {
	id, err := strconv.ParseInt(form.Get("id"), 10, 64)
	if err != nil || id < 1 {
		return nil, &siteFailure{400, "invalid site id"}
	}
	item, err := service.store.Get(ctx, id)
	if errors.Is(err, siteconfig.ErrNotFound) {
		return map[string]any{"code": -1, "msg": "站点不存在", "time": 0}, nil
	}
	if err != nil {
		return nil, siteStoreFailure(err)
	}
	configuration, err := service.configStore.Snapshot()
	if err != nil {
		return nil, &siteFailure{500, "site configuration could not be loaded"}
	}
	started := time.Now()
	ok, message, unsupported := checkSiteConnectionAdmitted(ctx, item, objectValue(configuration["app"]), service.client.Transport, func(ctx context.Context) error { return service.siteLimits.Wait(ctx, service.store, item.ID) }, service.connectionRenderer(item, configuration))
	if unsupported {
		return nil, &siteFailure{501, message}
	}
	code := -1
	if ok {
		code = 0
	}
	return map[string]any{"code": code, "msg": message, "time": time.Since(started).Milliseconds()}, nil
}

func (service siteService) serveCompatCookieUpdate(response http.ResponseWriter, request *http.Request) {
	if service.store == nil || service.configStore == nil {
		writeAPIError(response, http.StatusServiceUnavailable, 503, "native site configuration is unavailable")
		return
	}
	if !service.requireSiteAPIKey(response, request) {
		return
	}
	if !parseSiteForm(response, request) {
		return
	}
	id, err := strconv.ParseInt(request.Form.Get("site_id"), 10, 64)
	if err != nil || id < 1 {
		writeAPIError(response, http.StatusBadRequest, 400, "invalid site id")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 15*time.Second)
	defer cancel()
	if err := service.store.UpdateCookieAndAgent(ctx, id, request.Form.Get("site_cookie"), strings.TrimSpace(request.Form.Get("site_ua"))); err != nil {
		writeNativeSiteError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"code": 0, "messages": "请求发送成功"})
}

func (service siteService) requireSiteAPIKey(response http.ResponseWriter, request *http.Request) bool {
	configuration, err := service.configStore.Snapshot()
	if err != nil {
		writeAPIError(response, http.StatusInternalServerError, 500, "site configuration could not be loaded")
		return false
	}
	return requireConfiguredAPIKey(response, request, configuration)
}

func requireConfiguredAPIKey(response http.ResponseWriter, request *http.Request, configuration map[string]any) bool {
	secret := strings.TrimSpace(text(objectValue(configuration["security"])["api_key"]))
	provided := strings.TrimSpace(request.Header.Get("Authorization"))
	if parts := strings.Fields(provided); len(parts) != 0 {
		provided = parts[len(parts)-1]
	}
	queryKey := request.URL.Query().Get("apikey")
	if secret == "" || subtle.ConstantTimeCompare([]byte(secret), []byte(provided)) != 1 && subtle.ConstantTimeCompare([]byte(secret), []byte(queryKey)) != 1 {
		writeAPIError(response, http.StatusUnauthorized, 401, "API Key 无效")
		return false
	}
	return true
}

func (service siteService) serveCompatAPISites(response http.ResponseWriter, request *http.Request) {
	if service.store == nil || service.configStore == nil {
		writeAPIError(response, http.StatusServiceUnavailable, 503, "native site configuration is unavailable")
		return
	}
	if !service.requireSiteAPIKey(response, request) {
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 15*time.Second)
	defer cancel()
	items, err := service.nativeSiteList(ctx, false)
	if err != nil {
		writeAPIError(response, http.StatusInternalServerError, 500, "site list request failed")
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"code": 0, "success": true, "data": map[string]any{"user_sites": items}})
}
