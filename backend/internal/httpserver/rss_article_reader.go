package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/filterconfig"
	"github.com/0xforee/nas-tools/backend/internal/rssparserconfig"
	"github.com/0xforee/nas-tools/backend/internal/rsstaskconfig"
)

var rssArticleCommands = map[string]bool{"list_rss_articles": true, "rss_article_test": true}

type rssArticleReader struct {
	preview rssPreviewAPI
	names   rssNameAPI
}

func (reader rssArticleReader) read(ctx context.Context, cmd string, data map[string]any) (int, map[string]any) {
	if cmd == "rss_article_test" {
		title, _ := data["title"].(string)
		if text(data["taskid"]) == "" || title == "" {
			return 200, map[string]any{"code": -1}
		}
		return reader.names.testTitle(ctx, text(data["taskid"]), title)
	}
	return reader.preview.articles(ctx, text(data["id"]), nil, "")
}

func (reader rssArticleReader) handler(auth *nativeAuthentication, cmd string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !auth.requirePermission(w, r, "订阅管理") {
			return
		}
		data, err := decodeBrushFields(r.Body)
		if err != nil {
			writeAPIError(w, 400, 400, "RSS 请求格式无效")
			return
		}
		status, reply := reader.read(r.Context(), cmd, data)
		writeJSON(w, status, reply)
	}
}

func readClassicRSSArticles(ctx context.Context, path, cmd string, data map[string]any, out io.Writer) error {
	return withMediaCatalog(path, func(catalog mediaTitleCatalog) error {
		s := catalog.service
		tasks, err := rsstaskconfig.Open(s.databasePath)
		if err != nil {
			return err
		}
		defer tasks.Close()
		var worker *downloadService
		if cmd == "worker-downloads" || cmd == "worker-articles" {
			downloaders, err := downloaderconfig.Open(s.databasePath)
			if err != nil {
				return err
			}
			defer downloaders.Close()
			worker = &downloadService{client: s.client, downloaders: downloaders}
			if cmd == "worker-downloads" {
				return prepareClassicRSSDownloads(ctx, tasks, *worker, data, out)
			}
		}
		reader := rssArticleReader{}
		if cmd == "rss_article_test" {
			filters, err := filterconfig.Open(s.databasePath)
			if err != nil {
				return err
			}
			defer filters.Close()
			reader.names = rssNameAPI{tasks: tasks, filters: filters, recognition: mediaNameAPI{service: s, categories: catalog.categories}}
		} else {
			parsers, err := rssparserconfig.Open(s.databasePath)
			if err != nil {
				return err
			}
			defer parsers.Close()
			reader.preview = rssPreviewAPI{tasks: tasks, parsers: parsers, config: s.configStore, transport: http.DefaultTransport}
			if worker != nil {
				_, reply := reader.preview.articles(ctx, text(data["id"]), worker, text(data["interval"]))
				return json.NewEncoder(out).Encode(reply)
			}
		}
		_, reply := reader.read(ctx, cmd, data)
		if msg, ok := reply["message"]; ok {
			reply["msg"] = msg
		}
		return json.NewEncoder(out).Encode(reply)
	})
}

// Resolve statuses in order. A pending receipt stops a selection at the same
// article as the downloader, while earlier new articles can still be submitted.
func prepareClassicRSSDownloads(parent context.Context, tasks *rsstaskconfig.Store, service downloadService, data map[string]any, out io.Writer) error {
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	id, err := strconv.ParseInt(text(data["taskid"]), 10, 64)
	if err != nil || id <= 0 {
		return json.NewEncoder(out).Encode(map[string]int{"code": 1})
	}
	raw, err := json.Marshal(data["articles"])
	if err != nil {
		return err
	}
	articles, err := selectedRSSArticles(raw, 0)
	if err != nil {
		return json.NewEncoder(out).Encode(map[string]any{"code": 1, "msg": err.Error()})
	}
	if len(articles) == 0 {
		return json.NewEncoder(out).Encode(map[string]int{"code": 2})
	}
	task, err := tasks.Get(ctx, id)
	if errors.Is(err, rsstaskconfig.ErrNotFound) {
		return json.NewEncoder(out).Encode(map[string]int{"code": 1})
	}
	if err != nil {
		return err
	}
	pending := false
	remaining := []rssDownloadArticle{}
	for _, a := range articles {
		state, err := service.rssArticleState(ctx, tasks, id, rsstaskconfig.Article{Title: a.Title, Year: a.Year, Enclosure: a.Enclosure})
		if err != nil {
			return err
		}
		if state == "pending" {
			pending = true
			break
		}
		if state == "new" {
			remaining = append(remaining, a)
		}
	}
	return json.NewEncoder(out).Encode(map[string]any{"code": 0, "pending": pending, "articles": remaining, "task": rssTaskView(task, nil)})
}
