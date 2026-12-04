package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/filterconfig"
	"github.com/0xforee/nas-tools/backend/internal/rssparserconfig"
	"github.com/0xforee/nas-tools/backend/internal/rsstaskconfig"
)

var rssManagementPaths = map[string]string{
	"get_userrss_task": "/api/v1/rss/info", "update_userrss_task": "/api/v1/rss/update", "delete_userrss_task": "/api/v1/rss/delete", "check_userrss_task": "status",
	"get_rssparser": "/api/v1/rss/parser/info", "update_rssparser": "/api/v1/rss/parser/update", "delete_rssparser": "/api/v1/rss/parser/delete",
	"list_rss_history": "/api/v1/rss/item/history", "rss_articles_check": "/api/v1/rss/item/set",
}

func (api rssTaskAPI) managementStatus(ctx context.Context, data map[string]any) (int, map[string]any) {
	flag := text(data["flag"])
	if flag != "enable" && flag != "disable" {
		return rssFailure(400, "任务状态无效")
	}
	var ids []int64
	if v := data["ids"]; v != nil {
		items, ok := v.([]any)
		if !ok {
			return rssFailure(400, "任务编号列表无效")
		}
		for _, raw := range items {
			id, err := strconv.ParseInt(text(raw), 10, 64)
			if err != nil || id < 1 {
				return rssFailure(400, "任务编号无效")
			}
			ids = append(ids, id)
		}
	}
	if err := api.tasks.SetEnabled(ctx, ids, flag == "enable"); err != nil {
		if errors.Is(err, rsstaskconfig.ErrNotFound) {
			return 200, map[string]any{"code": 1, "msg": "选中的任务已不存在"}
		}
		return rssFailure(502, "自定义订阅状态设置失败")
	}
	return 200, map[string]any{"code": 0, "msg": ""}
}

func (api rssTaskAPI) managementResult(ctx context.Context, cmd string, data map[string]any) (int, map[string]any) {
	if cmd == "rss_articles_check" {
		items, ok := data["articles"].([]any)
		if data["articles"] == nil || (ok && len(items) == 0) {
			return 200, map[string]any{"code": 2}
		}
		if !ok {
			return rssFailure(400, "报文无效")
		}
		id, err := strconv.ParseInt(text(data["taskid"]), 10, 64)
		if err != nil || id < 1 {
			return rssFailure(400, "任务编号无效")
		}
		articles := make([]rsstaskconfig.Article, 0, len(items))
		for _, raw := range items {
			item, ok := raw.(map[string]any)
			title, _ := item["title"].(string)
			if !ok || strings.TrimSpace(title) == "" {
				return rssFailure(400, "报文标题无效")
			}
			enclosure, _ := item["enclosure"].(string)
			year := []rune(text(item["year"]))
			articles = append(articles, rsstaskconfig.Article{Title: title, Enclosure: enclosure, Year: string(year[:min(len(year), 4)])})
		}
		return api.articleStatus(ctx, id, text(data["flag"]), articles)
	}
	if cmd == "check_userrss_task" {
		return api.managementStatus(ctx, data)
	}
	if cmd == "get_userrss_task" && text(data["id"]) == "" {
		status, reply := api.list(ctx)
		if status != 200 {
			return status, reply
		}
		return 200, map[string]any{"code": 0, "detail": reply["data"].(map[string]any)["tasks"]}
	}
	if cmd == "get_rssparser" && text(data["id"]) == "" {
		items, err := api.parsers.List(ctx)
		if err != nil {
			return rssFailure(502, "解析器读取失败")
		}
		return 200, map[string]any{"code": 0, "detail": items}
	}
	path := rssManagementPaths[cmd]
	if path == "" {
		return rssFailure(400, "未知 RSS 操作")
	}
	form := url.Values{}
	for k, v := range data {
		switch value := v.(type) {
		case bool:
			if value {
				form.Set(k, "Y")
			} else {
				form.Set(k, "N")
			}
		case string, json.Number:
			form.Set(k, text(v))
		case nil:
		default:
			if k != "address_parser" && k != "sites" && k != "articles" {
				return rssFailure(400, "RSS 参数格式无效")
			}
			raw, err := json.Marshal(v)
			if err != nil {
				return rssFailure(400, "RSS 参数格式无效")
			}
			form.Set(k, string(raw))
		}
	}
	return api.formResult(ctx, path, form)
}

func (api rssTaskAPI) managementHandler(auth *nativeAuthentication, cmd string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !auth.requirePermission(w, r, "订阅管理") {
			return
		}
		data, err := decodeBrushFields(r.Body)
		if err != nil {
			writeAPIError(w, 400, 400, "RSS 请求格式无效")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		status, reply := api.managementResult(ctx, cmd, data)
		writeJSON(w, status, reply)
	}
}

func RSSManagementCommand(ctx context.Context, path, cmd string, in io.Reader, out io.Writer) error {
	data, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	switch cmd {
	case "list_rss_articles", "rss_article_test", "worker-articles", "worker-downloads":
		return readClassicRSSArticles(ctx, path, cmd, data, out)
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	db := (config.Application{Path: path}).UserDatabasePath()
	tasks, err := rsstaskconfig.Open(db)
	if err != nil {
		return err
	}
	defer tasks.Close()
	if cmd == "schedules" {
		items, err := tasks.ActiveSchedules(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(items)
	}
	parsers, err := rssparserconfig.Open(db)
	if err != nil {
		return err
	}
	defer parsers.Close()
	filters, err := filterconfig.Open(db)
	if err != nil {
		return err
	}
	defer filters.Close()
	api := rssTaskAPI{tasks: tasks, parsers: parsers, filters: filters}
	_, reply := api.managementResult(ctx, cmd, data)
	return json.NewEncoder(out).Encode(reply)
}
