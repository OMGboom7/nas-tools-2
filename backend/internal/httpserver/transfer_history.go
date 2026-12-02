package httpserver

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/transferhistory"
	_ "modernc.org/sqlite"
)

type transferHistoryAPI struct{ database string }

var transferModes = map[string]string{
	"硬链接": "link", "软链接": "softlink", "复制": "copy", "移动": "move",
	"Rclone复制": "rclonecopy", "Rclone移动": "rclone", "Minio复制": "miniocopy", "Minio移动": "minio",
}

func (api transferHistoryAPI) serveHTTP(response http.ResponseWriter, request *http.Request) {
	if request.Header.Get("Authorization") == "" {
		writeAPIError(response, http.StatusUnauthorized, 401, "missing authorization token")
		return
	}
	if api.database == "" {
		writeAPIError(response, http.StatusServiceUnavailable, 503, "native database is unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 10*time.Second)
	defer cancel()
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: api.database}).String()+"?mode=ro")
	if err != nil {
		writeAPIError(response, http.StatusBadGateway, 502, "transfer history is unavailable")
		return
	}
	defer db.Close()
	switch request.URL.Path {
	case "/api/v1/organization/history/list":
		api.list(response, request, ctx, db)
	case "/api/v1/organization/history/statistics":
		api.statistics(response, ctx, db)
	default:
		writeAPIError(response, http.StatusNotFound, 404, "transfer history endpoint not found")
	}
}

func (api transferHistoryAPI) list(response http.ResponseWriter, request *http.Request, ctx context.Context, db *sql.DB) {
	request.Body = http.MaxBytesReader(response, request.Body, 16<<10)
	if err := request.ParseForm(); err != nil {
		writeAPIError(response, http.StatusBadRequest, 400, "invalid history request")
		return
	}
	page, pageSize := 1, 30
	if raw := request.Form.Get("page"); raw != "" {
		var err error
		page, err = strconv.Atoi(raw)
		if err != nil || page < 1 {
			writeAPIError(response, http.StatusBadRequest, 400, "invalid history page")
			return
		}
	}
	if raw := request.Form.Get("pagenum"); raw != "" {
		var err error
		pageSize, err = strconv.Atoi(raw)
		if err != nil || pageSize < 1 || pageSize > 200 {
			writeAPIError(response, http.StatusBadRequest, 400, "invalid history page size")
			return
		}
	}
	keyword := strings.TrimSpace(request.Form.Get("keyword"))
	if len(keyword) > 256 || page > 1000000 {
		writeAPIError(response, http.StatusBadRequest, 400, "invalid history request")
		return
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		writeAPIError(response, http.StatusBadGateway, 502, "transfer history is unavailable")
		return
	}
	defer tx.Rollback()
	result, err := transferhistory.HistoryPage(ctx, tx, keyword, int64(pageSize), int64((page-1)*pageSize))
	if isMissingTransferHistory(err) {
		writeJSON(response, http.StatusOK, map[string]any{"code": 0, "total": 0, "result": []any{}, "totalPage": 1, "pageNum": pageSize})
		return
	}
	if err != nil {
		writeAPIError(response, http.StatusBadGateway, 502, "transfer history is unavailable")
		return
	}
	for _, item := range result.Rows {
		mode, _ := item["MODE"].(string)
		item["SYNC_MODE"], item["RMT_MODE"] = item["MODE"], transferModes[mode]
		if mode == "" || transferModes[mode] == "" {
			item["RMT_MODE"] = nil
		}
	}
	writeJSON(response, http.StatusOK, map[string]any{"code": 0, "total": result.Total, "result": result.Rows, "totalPage": result.Total/int64(pageSize) + 1, "pageNum": pageSize})
}

func (api transferHistoryAPI) statistics(response http.ResponseWriter, ctx context.Context, db *sql.DB) {
	rows, err := transferhistory.DailyCounts(ctx, db, 90)
	labels := []string{}
	movies, tvs, anime := []int{}, []int{}, []int{}
	if isMissingTransferHistory(err) {
		writeJSON(response, http.StatusOK, map[string]any{"code": 0, "Labels": labels, "MovieNums": movies, "TvNums": tvs, "AnimeNums": anime})
		return
	}
	if err != nil {
		writeAPIError(response, http.StatusBadGateway, 502, "transfer statistics are unavailable")
		return
	}
	for _, row := range rows {
		count := row.Count
		kind := ""
		if row.Kind != nil {
			kind = *row.Kind
		}
		if count == 0 {
			continue
		}
		found := false
		for _, label := range labels {
			if label == row.Day {
				found = true
				break
			}
		}
		if !found {
			labels = append(labels, row.Day)
		}
		switch kind {
		case "电影":
			movies, tvs, anime = append(movies, count), append(tvs, 0), append(anime, 0)
		case "电视剧":
			movies, tvs, anime = append(movies, 0), append(tvs, count), append(anime, 0)
		default:
			movies, tvs, anime = append(movies, 0), append(tvs, 0), append(anime, count)
		}
	}
	writeJSON(response, http.StatusOK, map[string]any{"code": 0, "Labels": labels, "MovieNums": movies, "TvNums": tvs, "AnimeNums": anime})
}

func isMissingTransferHistory(err error) bool {
	return err != nil && !errors.Is(err, context.Canceled) && strings.Contains(err.Error(), "no such table: TRANSFER_HISTORY")
}
