package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/builtinindexer"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
)

// Keep this projection on the server: it contains credentials needed for
// merging updates. Only safeSiteDetail/siteSummary may reach React.
func nativeSiteRecord(item siteconfig.Site) (map[string]any, error) {
	note := map[string]any{}
	if item.Note != "" && item.Note != "null" {
		if err := json.Unmarshal([]byte(item.Note), &note); err != nil {
			return nil, errors.New("invalid stored site attributes")
		}
	}
	rss := strings.Contains(item.Include, "D") && item.RSSURL != ""
	brush := strings.Contains(item.Include, "S") && item.RSSURL != "" && item.Cookie != ""
	address := defaultString(item.SignURL, item.RSSURL)
	_, mteam := builtinindexer.MTeamAPIOrigin(address)
	authenticated := item.Cookie != "" || (mteam && strings.TrimSpace(item.APIKey) != "")
	statistic := strings.Contains(item.Include, "T") && address != "" && authenticated
	uses := make([]any, 0, 3)
	for _, flag := range []struct {
		code    string
		enabled bool
	}{{"D", rss}, {"S", brush}, {"T", statistic}} {
		if flag.enabled {
			uses = append(uses, flag.code)
		}
	}
	record := map[string]any{
		"id": item.ID, "name": item.Name, "pri": item.Priority,
		"rssurl": item.RSSURL, "signurl": item.SignURL, "cookie": item.Cookie, "api_key": item.APIKey,
		"rss_enable": rss, "brush_enable": brush, "statistic_enable": statistic, "uses": uses,
		"strict_url": safeSiteOrigin(defaultString(item.SignURL, item.RSSURL)),
		"parse":      note["parse"] == "Y", "unread_msg_notify": note["message"] == "Y",
		"chrome": note["chrome"] == "Y", "proxy": note["proxy"] == "Y", "subtitle": note["subtitle"] == "Y",
	}
	for _, key := range []string{"rule", "download_setting", "ua", "tags", "limit_interval", "limit_count", "limit_seconds"} {
		record[key] = note[key]
	}
	return record, nil
}

func (service siteService) nativeSiteList(ctx context.Context, rssOnly bool) ([]any, error) {
	items, err := service.store.List(ctx)
	if err != nil {
		return nil, err
	}
	values := make([]any, 0, len(items))
	for _, item := range items {
		record, err := nativeSiteRecord(item)
		if err != nil {
			return nil, err
		}
		if rssOnly && !truthy(record["rss_enable"]) {
			continue
		}
		values = append(values, record)
	}
	return values, nil
}

func writeNativeSiteError(response http.ResponseWriter, err error) {
	failure := siteStoreFailure(err)
	writeAPIError(response, failure.status, failure.status, failure.message)
}

type siteFailure struct {
	status  int
	message string
}

func siteStoreFailure(err error) *siteFailure {
	switch {
	case errors.Is(err, siteconfig.ErrNotFound):
		return &siteFailure{404, "站点不存在"}
	case errors.Is(err, siteconfig.ErrChanged):
		return &siteFailure{409, "站点配置已变化，请刷新后重试"}
	case errors.Is(err, siteconfig.ErrDuplicate):
		return &siteFailure{409, "站点名称重复"}
	default:
		return &siteFailure{500, "站点数据库操作失败"}
	}
}
