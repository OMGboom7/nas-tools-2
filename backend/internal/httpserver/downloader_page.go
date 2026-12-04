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

	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

var downloaderPagePaths = map[string]string{
	"get_downloaders":   "list",
	"update_downloader": "add",
	"check_downloader":  "check",
	"del_downloader":    "delete",
	"test_downloader":   "test",
}

func (api downloaderConfigurationAPI) saveClient(ctx context.Context, form url.Values) (map[string]any, *filterFailure) {
	var item downloaderconfig.Downloader
	if rawID := strings.TrimSpace(form.Get("did")); rawID != "" {
		id, err := strconv.ParseInt(rawID, 10, 64)
		item.ID = id
		if err != nil || id <= 0 {
			return nil, &filterFailure{400, "下载器 ID 格式错误"}
		}
	}
	item.Name = strings.TrimSpace(form.Get("name"))
	item.Type = strings.ToLower(strings.TrimSpace(form.Get("type")))
	item.RmtMode = strings.TrimSpace(form.Get("rmt_mode"))
	item.Config = form.Get("config")
	item.DownloadDir = form.Get("download_dir")
	if item.DownloadDir == "" {
		item.DownloadDir = "[]"
	}
	var conf map[string]json.RawMessage
	var dirs []map[string]json.RawMessage
	if item.Name == "" || len(item.Name) > 128 || !supportedDownloaderType(item.Type) ||
		json.Unmarshal([]byte(item.Config), &conf) != nil || conf == nil || json.Unmarshal([]byte(item.DownloadDir), &dirs) != nil || dirs == nil {
		return nil, &filterFailure{400, "下载器配置不完整"}
	}
	var ok bool
	if item.Enabled, ok = zeroOneInt(form.Get("enabled")); !ok {
		return nil, &filterFailure{400, "下载器启用状态错误"}
	}
	if item.Transfer, ok = zeroOneInt(form.Get("transfer")); !ok {
		return nil, &filterFailure{400, "下载器监控状态错误"}
	}
	if item.OnlyNastool, ok = zeroOneInt(form.Get("only_nastool")); !ok {
		return nil, &filterFailure{400, "下载器隔离状态错误"}
	}
	if item.MatchPath, ok = zeroOneInt(defaultString(form.Get("match_path"), "0")); !ok {
		return nil, &filterFailure{400, "下载器目录隔离状态错误"}
	}
	saved, err := api.store.Upsert(ctx, item)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, downloaderconfig.ErrNotFound) {
			status = http.StatusNotFound
		}
		return nil, &filterFailure{status, "下载器保存失败"}
	}
	return map[string]any{"id": saved.ID}, nil
}

func (api downloaderConfigurationAPI) clientHandler(cmd string, classic bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !api.requireAdministrator(w, r) {
			return
		}
		if classic {
			writeJSON(w, 200, api.classicClient(r.Context(), cmd, r.Body))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		if r.ParseForm() != nil {
			writeAPIError(w, 400, 400, "下载器请求格式错误")
			return
		}
		result, failure := api.clientResult(r.Context(), cmd, r.Form, false)
		if failure != nil {
			writeAPIError(w, failure.status, failure.status, failure.message)
			return
		}
		if cmd == "test_downloader" {
			writeJSON(w, 200, result)
			return
		}
		writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": result})
	}
}

func (api downloaderConfigurationAPI) classicClient(ctx context.Context, cmd string, in io.Reader) map[string]any {
	var data map[string]json.RawMessage
	input := &io.LimitedReader{R: in, N: (2 << 20) + 1}
	decoder := json.NewDecoder(input)
	err := decoder.Decode(&data)
	if err != nil && err != io.EOF || decoder.Decode(new(any)) != io.EOF || input.N == 0 {
		return map[string]any{"code": 1, "msg": "下载器请求格式错误"}
	}
	form := url.Values{}
	for k, raw := range data {
		if string(raw) == "null" {
			continue
		}
		var v string
		if json.Unmarshal(raw, &v) == nil {
			form.Set(k, v)
			continue
		}
		if (k == "did" || k == "value") && (string(raw) == "true" || string(raw) == "false") {
			return map[string]any{"code": 1, "msg": "下载器 ID 格式错误"}
		}
		switch string(raw) {
		case "true":
			v = "1"
		case "false":
			v = "0"
		default:
			v = string(raw)
		}
		form.Set(k, v)
	}
	if string(data["did"]) == "0" {
		form.Del("did")
	}
	result, failure := api.clientResult(ctx, cmd, form, true)
	if failure != nil {
		return map[string]any{"code": 1, "msg": failure.message}
	}
	if cmd == "test_downloader" {
		delete(result, "success")
	} else {
		result["code"] = 0
	}
	return result
}

func (api downloaderConfigurationAPI) clientResult(ctx context.Context, cmd string, form url.Values, classic bool) (map[string]any, *filterFailure) {
	raw := strings.TrimSpace(form.Get("did"))
	id, err := strconv.ParseInt(raw, 10, 64)
	valid := err == nil && id > 0
	switch cmd {
	case "get_downloaders":
		if raw != "" && !valid {
			return nil, &filterFailure{400, "下载器 ID 格式错误"}
		}
		overview := serviceOverviewService{systemConfig: api.system, downloaders: api.store}
		result, err := overview.downloaderPayload(ctx, id)
		if errors.Is(err, downloaderconfig.ErrNotFound) {
			return map[string]any{"detail": nil}, nil
		}
		if err != nil {
			return nil, &filterFailure{500, "下载器读取失败"}
		}
		return result, nil
	case "get_default_downloader":
		value, err := api.system.Get(ctx, "DefaultDownloader")
		if err != nil {
			return nil, &filterFailure{500, "默认下载器读取失败"}
		}
		did, err := strconv.ParseInt(value, 10, 64)
		if err != nil || did <= 0 {
			return map[string]any{"id": ""}, nil
		}
		if _, err = api.store.Get(ctx, did); errors.Is(err, downloaderconfig.ErrNotFound) {
			value = ""
		} else if err != nil {
			return nil, &filterFailure{500, "下载器读取失败"}
		}
		return map[string]any{"id": value}, nil
	case "default_downloader":
		if err := setDownloadDefault(ctx, api.system, "DefaultDownloader", form.Get("value")); err != nil {
			if errors.Is(err, downloaderconfig.ErrNotFound) {
				return nil, &filterFailure{400, "下载器不存在"}
			}
			return nil, &filterFailure{500, "默认下载器设置失败"}
		}
	case "update_downloader":
		return api.saveClient(ctx, form)
	case "del_downloader":
		if !valid {
			return nil, &filterFailure{400, "下载器 ID 格式错误"}
		}
		err := deleteDownloadClient(ctx, api.system, id)
		if errors.Is(err, downloaderconfig.ErrNotFound) && classic {
			return map[string]any{}, nil
		}
		if errors.Is(err, downloaderconfig.ErrNotFound) {
			return nil, &filterFailure{404, "下载器不存在"}
		}
		if err != nil {
			return nil, &filterFailure{500, "删除下载器失败"}
		}
	case "check_downloader":
		value, ok := zeroOneInt(form.Get("checked"))
		if !valid || !ok {
			return nil, &filterFailure{400, "下载器状态参数错误"}
		}
		if err := api.store.SetFlag(ctx, id, form.Get("flag"), value); err != nil {
			return nil, &filterFailure{400, "下载器状态更新失败"}
		}
	case "test_downloader":
		return api.testClient(ctx, form, classic)
	default:
		return nil, &filterFailure{400, "未知下载器操作"}
	}
	return map[string]any{}, nil
}

func deleteDownloadClient(ctx context.Context, system *systemconfig.Store, id int64) error {
	return system.Transaction(ctx, func(tx *sql.Tx) error {
		if err := downloaderconfig.DeleteIn(ctx, tx, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM SYSTEM_DICT WHERE TYPE='SystemConfig' AND KEY='DefaultDownloader'
            AND (SELECT VALUE FROM SYSTEM_DICT WHERE TYPE='SystemConfig' AND KEY='DefaultDownloader' ORDER BY ID DESC LIMIT 1)=?`, strconv.FormatInt(id, 10))
		return err
	})
}
