package httpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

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
	return reader.preview.articles(ctx, text(data["id"]), cmd == "worker-articles", text(data["interval"]))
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
		}
		_, reply := reader.read(ctx, cmd, data)
		if msg, ok := reply["message"]; ok {
			reply["msg"] = msg
		}
		return json.NewEncoder(out).Encode(reply)
	})
}
