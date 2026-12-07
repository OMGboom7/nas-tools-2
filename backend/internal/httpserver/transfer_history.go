package httpserver

import (
	"context"
	"database/sql"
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
	"github.com/0xforee/nas-tools/backend/internal/organization"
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
	op := "get_transfer_statistics"
	fields := map[string]any{}
	if request.URL.Path == "/api/v1/organization/history/list" {
		op = "get_transfer_history"
		request.Body = http.MaxBytesReader(response, request.Body, 16<<10)
		if err := request.ParseForm(); err != nil {
			writeAPIError(response, 400, 400, "invalid history request")
			return
		}
		for _, key := range []string{"page", "pagenum", "keyword"} {
			fields[key] = request.Form.Get(key)
		}
	}
	api.respond(response, request, op, fields, nil, "")
}

var transferRecordCommands = map[string]bool{
	"get_transfer_statistics": true, "get_transfer_history": true, "get_unknown_list": true,
	"get_unknown_list_by_page": true, "del_unknown_path": true, "truncate_transfer_unknown": true,
}

var errRecordQuery = errors.New("整理记录请求无效")

func (api transferHistoryAPI) classicHandler(auth *nativeAuthentication, store *organization.Store, op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if op == "del_unknown_path" || op == "truncate_transfer_unknown" {
			if !(configurationAPI{authentication: auth}).requireAdministrator(w, r) {
				return
			}
		} else if op != "get_transfer_statistics" && !auth.requirePermission(w, r, "媒体整理") {
			return
		}
		claims, err := auth.service.VerifyToken(r.Header.Get("Authorization"))
		if err != nil {
			writeAPIError(w, 401, 401, "登录已过期")
			return
		}
		fields, err := decodeBrushFields(r.Body)
		if err != nil {
			writeAPIError(w, 400, 400, "整理记录请求无效")
			return
		}
		api.respond(w, r, op, fields, store, claims.Username)
	}
}

func (api transferHistoryAPI) respond(w http.ResponseWriter, r *http.Request, op string, fields map[string]any, store *organization.Store, actor string) {
	result, err := api.run(r.Context(), op, fields, store, actor)
	if errors.Is(err, errRecordQuery) {
		writeAPIError(w, 400, 400, err.Error())
		return
	}
	if err != nil {
		writeOrganizationError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func (api transferHistoryAPI) run(ctx context.Context, op string, fields map[string]any, store *organization.Store, actor string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if !transferRecordCommands[op] {
		return nil, errRecordQuery
	}
	if op == "del_unknown_path" || op == "truncate_transfer_unknown" {
		if actor == "" {
			return nil, organization.ErrState
		}
		if store == nil {
			var err error
			store, err = organization.OpenStore(api.database)
			if err != nil {
				return nil, err
			}
			defer store.Close()
		}
		if op == "truncate_transfer_unknown" {
			return map[string]any{"code": 0, "result": true}, store.ClearPendingUnknown(ctx, actor)
		}
		raw, err := json.Marshal(fields["id"])
		if err != nil {
			return nil, errRecordQuery
		}
		selectors, err := parseUnknownIDs(raw, 0)
		if err != nil {
			return nil, errRecordQuery
		}
		err = store.DeleteSelectedUnknown(ctx, selectors, actor)
		return map[string]any{"retcode": 0}, err
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: api.database}).String()+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if op == "get_transfer_statistics" {
		return recordStatistics(ctx, db)
	}
	page, pageSize := 1, 30
	if raw := text(fields["page"]); raw != "" {
		var err error
		page, err = strconv.Atoi(raw)
		if err != nil || page < 1 {
			return nil, errRecordQuery
		}
	}
	if raw := text(fields["pagenum"]); raw != "" {
		var err error
		pageSize, err = strconv.Atoi(raw)
		if err != nil || pageSize < 1 || pageSize > 200 {
			return nil, errRecordQuery
		}
	}
	keyword := strings.TrimSpace(text(fields["keyword"]))
	if len(keyword) > 256 || page > 1000000 {
		return nil, errRecordQuery
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	history := op == "get_transfer_history"
	var result transferhistory.PageResult
	switch op {
	case "get_unknown_list":
		result.Rows, err = transferhistory.Pending(ctx, tx)
	case "get_unknown_list_by_page":
		result, err = transferhistory.UnknownPage(ctx, tx, keyword, int64(pageSize), int64((page-1)*pageSize))
	default:
		result, err = transferhistory.HistoryPage(ctx, tx, keyword, int64(pageSize), int64((page-1)*pageSize))
	}
	if err != nil && !isMissingTransferHistory(err) && !strings.Contains(err.Error(), "no such table: TRANSFER_UNKNOWN") {
		return nil, err
	}
	items := make([]map[string]any, 0, len(result.Rows))
	for _, row := range result.Rows {
		mode, _ := row["MODE"].(string)
		if history {
			row["idText"] = text(row["ID"])
			row["SYNC_MODE"], row["RMT_MODE"] = row["MODE"], recordMode(mode)
			items = append(items, row)
		} else if path, _ := row["PATH"].(string); path != "" {
			dest, _ := row["DEST"].(string)
			item := unknownDisplayRow(row["ID"], path, dest, mode)
			if op == "get_unknown_list_by_page" {
				item["idText"] = text(row["ID"])
			}
			items = append(items, item)
		}
	}
	if op == "get_unknown_list" {
		return map[string]any{"code": 0, "items": items}, nil
	}
	data := map[string]any{"code": 0, "total": result.Total, "totalPage": result.Total/int64(pageSize) + 1, "pageNum": pageSize, "currentPage": page}
	if history {
		data["result"] = items
	} else {
		data["items"] = items
	}
	return data, nil
}

func recordMode(mode string) any {
	if mode == "" {
		return ""
	}
	if key, ok := transferModes[mode]; ok {
		return key
	}
	return nil
}

func unknownDisplayRow(id any, path, dest, mode string) map[string]any {
	path = strings.ReplaceAll(path, "\\", "/")
	return map[string]any{"id": id, "path": path, "to": strings.ReplaceAll(dest, "\\", "/"), "name": path, "sync_mode": mode, "rmt_mode": recordMode(mode)}
}

func recordStatistics(ctx context.Context, db *sql.DB) (map[string]any, error) {
	rows, err := transferhistory.DailyCounts(ctx, db, 90)
	labels := []string{}
	movies, tvs, anime := []int{}, []int{}, []int{}
	if isMissingTransferHistory(err) {
		return map[string]any{"code": 0, "Labels": labels, "MovieNums": movies, "TvNums": tvs, "AnimeNums": anime}, nil
	}
	if err != nil {
		return nil, err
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
		if len(labels) == 0 || labels[len(labels)-1] != row.Day {
			labels = append(labels, row.Day)
			movies, tvs, anime = append(movies, 0), append(tvs, 0), append(anime, 0)
		}
		i := len(labels) - 1
		switch kind {
		case "电影":
			movies[i] += count
		case "电视剧":
			tvs[i] += count
		default:
			anime[i] += count
		}
	}
	return map[string]any{"code": 0, "Labels": labels, "MovieNums": movies, "TvNums": tvs, "AnimeNums": anime}, nil
}

func isMissingTransferHistory(err error) bool {
	return err != nil && !errors.Is(err, context.Canceled) && strings.Contains(err.Error(), "no such table: TRANSFER_HISTORY")
}

// TransferRecordsCommand serves the remaining Flask callers from the same Go implementation.
func TransferRecordsCommand(ctx context.Context, path, op string, input io.Reader, output io.Writer) error {
	fields, err := decodeBrushFields(input)
	if err != nil {
		return err
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	api := transferHistoryAPI{database: (config.Application{Path: path}).UserDatabasePath()}
	if op == "del_unknown_path" || op == "truncate_transfer_unknown" {
		app, configErr := config.LoadApplication(path)
		if configErr != nil {
			return configErr
		}
		if actor := text(fields["actor"]); actor == "" || actor != app.App.LoginUser {
			return json.NewEncoder(output).Encode(map[string]any{"code": 403, "msg": "需要管理员权限"})
		}

	}
	result, err := api.run(ctx, op, fields, nil, text(fields["actor"]))
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(result)
}
