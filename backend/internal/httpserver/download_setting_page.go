package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

func isDownloadProfileCommand(cmd string) bool {
	switch cmd {
	case "get_download_setting", "update_download_setting", "delete_download_setting", "get_download_dirs", "default_download_setting":
		return true
	}
	return false
}

func (api downloaderConfigurationAPI) defaultSettingID(ctx context.Context) (string, error) {
	id, err := api.system.Get(ctx, "DefaultDownloadSetting")
	if err != nil {
		return "", err
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return "-1", nil
	}
	_, err = api.store.GetSetting(ctx, n)
	if errors.Is(err, downloaderconfig.ErrSettingNotFound) {
		return "-1", nil
	}
	return id, err
}

func (api downloaderConfigurationAPI) profileForm(cmd string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !api.requireAdministrator(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		if r.ParseForm() != nil {
			writeAPIError(w, 400, 400, "下载设置参数无效")
			return
		}
		result, failure := api.profileResult(r.Context(), cmd, r.Form)
		if failure != nil {
			if cmd == "get_download_dirs" && failure.status == 404 {
				writeAPIError(w, 400, 400, failure.message)
				return
			}
			writeAPIError(w, failure.status, failure.status, failure.message)
			return
		}
		writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": result})
	}
}

func (api downloaderConfigurationAPI) profileHandler(cmd string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if cmd == "get_download_setting" || cmd == "get_download_dirs" {
			if _, err := api.authentication.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
				writeAPIError(w, 401, 401, "登录状态无效或已过期")
				return
			}
		} else if !api.requireAdministrator(w, r) {
			return
		}
		writeJSON(w, 200, api.classicProfile(r.Context(), cmd, r.Body))
	}
}

func (api downloaderConfigurationAPI) classicProfile(ctx context.Context, cmd string, in io.Reader) map[string]any {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return map[string]any{"code": -1, "msg": "下载设置参数无效"}
	}
	form := url.Values{}
	for key, value := range fields {
		switch v := value.(type) {
		case bool:
			if key != "is_paused" {
				return map[string]any{"code": -1, "msg": "下载设置参数无效"}
			}
			if v {
				form.Set(key, "1")
			} else {
				form.Set(key, "0")
			}
		case nil, string, json.Number:
			form.Set(key, text(value))
		default:
			return map[string]any{"code": -1, "msg": "下载设置参数无效"}
		}
	}
	if n, ok := fields["sid"].(json.Number); ok && n.String() == "0" {
		form.Del("sid")
	}
	if cmd == "delete_download_setting" && form.Get("sid") == "" {
		return map[string]any{"code": 0}
	}
	// Old forms accept decimal speed/time values and store whole units.
	if cmd == "update_download_setting" {
		for _, key := range []string{"upload_limit", "download_limit", "seeding_time_limit"} {
			raw := form.Get(key)
			if _, ok := optionalNonNegativeInt(raw); ok {
				continue
			}
			n, err := optionalNonNegativeFloat(raw)
			if err == nil && n < float64(math.MaxInt) {
				form.Set(key, strconv.Itoa(int(n)))
			}
		}
	}
	result, failure := api.profileResult(ctx, cmd, form)
	if failure != nil {
		if cmd == "delete_download_setting" && failure.status == 404 {
			return map[string]any{"code": 0}
		}
		if cmd == "get_download_dirs" && failure.status == 404 {
			return map[string]any{"code": 0, "paths": []string{}}
		}
		return map[string]any{"code": -1, "msg": failure.message}
	}
	result["code"] = 0
	return result
}

func (api downloaderConfigurationAPI) profileResult(ctx context.Context, cmd string, form url.Values) (map[string]any, *filterFailure) {
	sid := strings.TrimSpace(form.Get("sid"))
	switch cmd {
	case "get_download_setting":
		if sid != "" {
			item, err := api.downloadSetting(ctx, sid)
			if errors.Is(err, downloaderconfig.ErrSettingNotFound) {
				item = map[string]any{}
			} else if err != nil {
				return nil, &filterFailure{500, "下载设置读取失败"}
			}
			return map[string]any{"data": item}, nil
		}
		items, err := api.store.ListSettings(ctx)
		if err != nil {
			return nil, &filterFailure{500, "下载设置列表读取失败"}
		}
		preset, err := api.downloadSetting(ctx, "-1")
		if err != nil {
			return nil, &filterFailure{500, "预设下载设置读取失败"}
		}
		rows := []map[string]any{preset}
		defaultID, err := api.system.Get(ctx, "DefaultDownloadSetting")
		if err != nil {
			return nil, &filterFailure{500, "默认下载设置读取失败"}
		}
		effective := "-1"
		for _, item := range items {
			row, err := api.downloadSettingRecord(ctx, item)
			if err != nil {
				return nil, &filterFailure{500, "下载器名称读取失败"}
			}
			rows = append(rows, row)
			if strconv.FormatInt(item.ID, 10) == defaultID {
				effective = defaultID
			}
		}
		return map[string]any{"data": rows, "defaultId": effective}, nil
	case "get_default_download_setting":
		id, err := api.defaultSettingID(ctx)
		if err != nil {
			return nil, &filterFailure{500, "默认下载设置读取失败"}
		}
		return map[string]any{"id": id}, nil
	case "update_download_setting":
		return api.saveSetting(ctx, form)
	case "delete_download_setting":
		id, err := strconv.ParseInt(sid, 10, 64)
		if err != nil || id <= 0 {
			return nil, &filterFailure{400, "下载设置 ID 格式错误"}
		}
		err = api.system.Transaction(ctx, func(tx *sql.Tx) error {
			if err := downloaderconfig.DeleteSettingIn(ctx, tx, id); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "UPDATE SYSTEM_DICT SET VALUE='-1' WHERE TYPE='SystemConfig' AND KEY='DefaultDownloadSetting' AND VALUE=?", strconv.FormatInt(id, 10))
			return err
		})
		if errors.Is(err, downloaderconfig.ErrSettingNotFound) {
			return nil, &filterFailure{404, "下载设置不存在"}
		} else if err != nil {
			return nil, &filterFailure{500, "删除下载设置失败"}
		}
		return map[string]any{}, nil
	case "default_download_setting":
		if sid == "" {
			sid = form.Get("value")
		}
		err := setDownloadDefault(ctx, api.system, "DefaultDownloadSetting", sid)
		if errors.Is(err, downloaderconfig.ErrSettingNotFound) {
			return nil, &filterFailure{400, "默认下载设置不存在"}
		}
		if err != nil {
			return nil, &filterFailure{500, "保存默认下载设置失败"}
		}
		return map[string]any{}, nil
	case "get_download_dirs":
		if sid == "" && form.Get("site") != "" {
			note, err := api.sites.NoteByName(ctx, form.Get("site"))
			if err != nil {
				return nil, &filterFailure{500, "站点设置读取失败"}
			}
			if note != "" {
				var cfg struct {
					Setting json.RawMessage `json:"download_setting"`
				}
				if json.Unmarshal([]byte(note), &cfg) != nil {
					return nil, &filterFailure{500, "站点设置格式错误"}
				}
				if len(cfg.Setting) > 0 && json.Unmarshal(cfg.Setting, &sid) != nil {
					var id int64
					if json.Unmarshal(cfg.Setting, &id) != nil {
						return nil, &filterFailure{400, "站点下载设置格式错误"}
					}
					if id != 0 {
						sid = strconv.FormatInt(id, 10)
					}
				}
			}
		}
		paths, err := nativeDownloadSavePaths(ctx, api.store, api.system, sid)
		if errors.Is(err, downloaderconfig.ErrSettingNotFound) {
			return nil, &filterFailure{404, "下载设置不存在"}
		}
		if err != nil {
			return nil, &filterFailure{500, "下载目录读取失败"}
		}
		return map[string]any{"paths": paths}, nil
	}
	return nil, &filterFailure{400, "未知下载设置操作"}
}

func setDownloadDefault(ctx context.Context, system *systemconfig.Store, key, raw string) error {
	id, err := strconv.ParseInt(raw, 10, 64)
	query := "SELECT EXISTS(SELECT 1 FROM DOWNLOAD_SETTING WHERE ID=?)"
	missing := downloaderconfig.ErrSettingNotFound
	switch key {
	case "DefaultDownloadSetting":
		if err != nil || id != -1 && id <= 0 {
			return missing
		}
	case "DefaultDownloader":
		missing = downloaderconfig.ErrNotFound
		if err != nil || id <= 0 {
			return missing
		}
		query = "SELECT EXISTS(SELECT 1 FROM DOWNLOADER WHERE ID=?)"
	default:
		return systemconfig.ErrInvalidSetting
	}
	return system.Transaction(ctx, func(tx *sql.Tx) error {
		if id > 0 {
			var exists bool
			if err := tx.QueryRowContext(ctx, query, id).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return missing
			}
		}
		return systemconfig.UpdateManyTx(ctx, tx, []string{key}, func(map[string]string) (map[string]string, error) {
			return map[string]string{key: strconv.FormatInt(id, 10)}, nil
		})
	})
}

func DownloadSettingsCommand(ctx context.Context, path, cmd string, in io.Reader, out io.Writer) error {
	clientCommand := downloaderPagePaths[cmd] != "" || cmd == "default_downloader" || cmd == "get_default_downloader"
	if !clientCommand && !isDownloadProfileCommand(cmd) && cmd != "get_default_download_setting" {
		return errors.New("unknown download setting operation")
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	db := (config.Application{Path: path}).UserDatabasePath()
	store, err := downloaderconfig.Open(db)
	if err != nil {
		return err
	}
	defer store.Close()
	system, err := systemconfig.Open(db)
	if err != nil {
		return err
	}
	defer system.Close()
	api := downloaderConfigurationAPI{store: store, system: system, client: &http.Client{}}
	if clientCommand {
		return json.NewEncoder(out).Encode(api.classicClient(ctx, cmd, in))
	}
	if cmd == "get_download_dirs" {
		api.sites, err = siteconfig.Open(db)
		if err != nil {
			return err
		}
		defer api.sites.Close()
	}
	return json.NewEncoder(out).Encode(api.classicProfile(ctx, cmd, in))
}
