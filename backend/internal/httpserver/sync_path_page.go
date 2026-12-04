package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/organization"
)

var syncPathCommands = map[string]string{
	"get_sync_path": "list", "add_or_edit_sync_path": "update", "delete_sync_path": "delete", "check_sync_path": "status",
}

func (api organizationAPI) syncPathPage(ctx context.Context, action string, fields map[string]any, actor string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	failure := func(message string) map[string]any { return map[string]any{"code": 1, "msg": message} }
	if action == "list" {
		db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: api.service.databasePath}).String()+"?mode=ro&_pragma=busy_timeout(5000)")
		if err != nil {
			return nil, err
		}
		defer db.Close()
		records, err := organization.ReadSyncConfiguration(ctx, db)
		if err != nil {
			return nil, err
		}
		sid := text(fields["sid"])
		all := map[string]any{}
		for _, record := range records {
			key := strconv.FormatInt(record.ID, 10)
			if sid != "" && key != sid {
				continue
			}
			row := syncCompatRecord(record)
			row["id"] = record.ID
			if mode, ok := syncConfigMode(record.Mode); ok {
				row["syncmod"] = mode
			}
			if sid != "" {
				return map[string]any{"code": 0, "result": row}, nil
			}
			all[key] = row
		}
		return map[string]any{"code": 0, "result": all}, nil
	}
	if actor == "" || (action != "update" && action != "delete" && action != "status") {
		return failure("目录同步请求无效"), nil
	}
	allowed := syncCompatKeys(action)
	values := make(map[string]string, len(fields))
	for key, val := range fields {
		if !allowed[key] {
			return failure("目录同步参数无效"), nil
		}
		switch val.(type) {
		case string, json.Number, bool, nil:
			values[key] = text(val)
		default:
			return failure("目录同步参数无效"), nil
		}
	}
	if api.records == nil {
		store, err := organization.OpenStore(api.service.databasePath)
		if err != nil {
			return nil, err
		}
		defer store.Close()
		api.records = store
	}
	receipt, problem, err := api.changeSyncConfig(ctx, action, values, actor)
	if err != nil {
		return nil, err
	}
	if problem != nil {
		return failure(problem.message), nil
	}
	return map[string]any{"code": 0, "msg": "", "receipt": receipt.ID}, nil
}

func (api organizationAPI) syncPathHandler(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !(configurationAPI{authentication: api.auth}).requireAdministrator(w, r) {
			return
		}
		claims, err := api.auth.service.VerifyToken(r.Header.Get("Authorization"))
		if err != nil {
			writeAPIError(w, 401, 401, "登录已过期")
			return
		}
		fields, err := decodeBrushFields(r.Body)
		if err != nil {
			writeAPIError(w, 400, 400, "目录同步请求无效")
			return
		}
		result, err := api.syncPathPage(r.Context(), action, fields, claims.Username)
		if err != nil {
			writeOrganizationError(w, err)
			return
		}
		writeJSON(w, 200, result)
	}
}

func SyncPathCommand(ctx context.Context, path, cmd string, in io.Reader, out io.Writer) error {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	actor := text(fields["actor"])
	delete(fields, "actor")
	if cmd != "get_sync_path" {
		app, err := config.LoadApplication(path)
		if err != nil {
			return err
		}
		if actor == "" || actor != app.App.LoginUser {
			return json.NewEncoder(out).Encode(map[string]any{"code": 403, "msg": "需要管理员权限"})
		}
	}
	api := organizationAPI{service: subscriptionService{configStore: config.NewStore(path), databasePath: (config.Application{Path: path}).UserDatabasePath()}}
	result, err := api.syncPathPage(ctx, syncPathCommands[cmd], fields, actor)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
