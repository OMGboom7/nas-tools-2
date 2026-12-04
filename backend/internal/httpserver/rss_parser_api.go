package httpserver

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/rssparserconfig"
)

func (api rssTaskAPI) parserResult(ctx context.Context, path string, form url.Values) (int, map[string]any) {
	switch path {
	case "/api/v1/rss/parser/list":
		items, err := api.parsers.List(ctx)
		if err != nil {
			return rssFailure(http.StatusBadGateway, "RSS parser list is unavailable")
		}
		return http.StatusOK, map[string]any{"code": 0, "success": true, "data": map[string]any{"parsers": items}}
	case "/api/v1/rss/parser/info", "/api/v1/rss/parser/delete", "/api/v1/rss/parser/update":
	default:
		return rssFailure(http.StatusNotFound, "RSS parser endpoint not found")
	}
	rawID := strings.TrimSpace(form.Get("id"))
	id := int64(0)
	if rawID != "" {
		var err error
		id, err = strconv.ParseInt(rawID, 10, 64)
		if err != nil || id <= 0 {
			return rssFailure(http.StatusBadRequest, "invalid RSS parser id")
		}
	}
	if path != "/api/v1/rss/parser/update" && id == 0 {
		return rssFailure(http.StatusBadRequest, "RSS parser id is required")
	}
	switch path {
	case "/api/v1/rss/parser/info":
		item, err := api.parsers.Get(ctx, id)
		if errors.Is(err, rssparserconfig.ErrNotFound) {
			return http.StatusOK, map[string]any{"code": 0, "detail": map[string]any{}}
		}
		if err != nil {
			return rssFailure(http.StatusBadGateway, "RSS parser is unavailable")
		}
		return http.StatusOK, map[string]any{"code": 0, "detail": item}
	case "/api/v1/rss/parser/delete":
		if err := api.parsers.Delete(ctx, id); err != nil {
			if errors.Is(err, rssparserconfig.ErrNotFound) {
				return http.StatusOK, map[string]any{"code": 1}
			}
			return rssFailure(http.StatusBadGateway, "RSS parser could not be deleted")
		}
		return http.StatusOK, map[string]any{"code": 0}
	case "/api/v1/rss/parser/update":
		item := rssparserconfig.Parser{ID: id, Name: strings.TrimSpace(form.Get("name")), Type: strings.TrimSpace(form.Get("type")), Format: form.Get("format"), Params: form.Get("params")}
		if item.Name == "" || item.Type == "" || item.Format == "" || len(item.Name) > 200 || len(item.Type) > 32 || len(item.Format) > 128<<10 || len(item.Params) > 64<<10 {
			return rssFailure(http.StatusBadRequest, "invalid RSS parser configuration")
		}
		if _, err := api.parsers.Upsert(ctx, item); err != nil {
			return rssFailure(http.StatusBadGateway, "RSS parser could not be saved")
		}
		return http.StatusOK, map[string]any{"code": 0}
	}

	return rssFailure(404, "RSS parser endpoint not found")
}
