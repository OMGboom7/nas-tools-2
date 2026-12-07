package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/scraper"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

var errPreferenceChanged = errors.New("设置已被修改，请重新读取")

func preferenceType(key string) string {
	switch key {
	case "DefaultRssSettingMOV", "DefaultRssSettingTV":
		return "object"
	case "SyncLibrary", "UserIndexerSites":
		return "list"
	}
	return ""
}

func settingText(value any) (string, error) {
	switch v := value.(type) {
	case string:
		return v, nil
	case nil:
		return "", systemconfig.ErrInvalidSetting
	default:
		b, err := json.Marshal(v)
		return string(b), err
	}
}

func checkPreference(key, raw string) error {
	switch preferenceType(key) {
	case "list":
		var ids []string
		if json.Unmarshal([]byte(raw), &ids) != nil || ids == nil {
			return errors.New("设置值必须是字符串列表")
		}
	case "object":
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(raw), &fields) != nil || fields == nil {
			return errors.New("订阅默认设置必须是对象")
		}
	}
	if key == scraper.ConfigKey {
		if _, _, err := scraper.Parse(raw); err != nil {
			return errors.New("刮削配置无效")
		}
	}
	return nil
}

func saveSystemSetting(ctx context.Context, store *systemconfig.Store, key string, value any) *filterFailure {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 128 {
		return &filterFailure{400, "系统配置键无效"}
	}
	if strings.HasPrefix(key, "Go") || strings.HasPrefix(key, "go.") || strings.HasPrefix(key, "plugin.") || key == "UserInstalledPlugins" {
		return &filterFailure{400, "请通过相应的插件或任务设置修改此配置"}
	}
	if key == webScriptKey {
		return saveWebSettingValue(ctx, store, value)
	}
	raw, err := settingText(value)
	if err != nil || raw == "" || len(raw) > 1<<20 {
		return &filterFailure{400, "系统配置值无效"}
	}
	if err := checkPreference(key, raw); err != nil {
		return &filterFailure{400, err.Error()}
	}
	if key == "DefaultDownloader" || key == "DefaultDownloadSetting" {
		err = setDownloadDefault(ctx, store, key, raw)
	} else {
		err = store.Set(ctx, key, raw)
	}
	switch {
	case errors.Is(err, downloaderconfig.ErrNotFound):
		return &filterFailure{400, "下载器不存在"}
	case errors.Is(err, downloaderconfig.ErrSettingNotFound):
		return &filterFailure{400, "默认下载设置不存在"}
	case err != nil:
		return &filterFailure{500, "系统配置保存失败"}
	default:
		return nil
	}
}

func (api configurationAPI) setSystem(w http.ResponseWriter, r *http.Request) {
	if !api.requireAdministrator(w, r) {
		return
	}
	var key string
	var value any
	web := r.URL.Path == "/do"
	if web {
		fields, err := decodeBrushFields(r.Body)
		if err != nil {
			writeAPIError(w, 400, 400, "系统配置格式错误")
			return
		}
		key, _ = fields["key"].(string)
		value = fields["value"]
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		if r.ParseForm() != nil {
			writeAPIError(w, 400, 400, "系统配置格式错误")
			return
		}
		key, value = r.Form.Get("key"), r.Form.Get("value")
	}
	if failure := saveSystemSetting(r.Context(), api.system, key, value); failure != nil {
		if web {
			writeJSON(w, 200, map[string]any{"code": 1, "msg": failure.message})
		} else {
			writeAPIError(w, failure.status, failure.status, failure.message)
		}
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": map[string]any{}})
}

// Compare against the exact text read by this editor. Legacy callers still
// replace the whole setting, so their changes also invalidate an open editor.
func (api configurationAPI) preference(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !api.requireAdministrator(w, r) {
		return
	}
	key := r.PathValue("key")
	if preferenceType(key) == "" {
		writeAPIError(w, 404, 404, "设置项不存在")
		return
	}
	if r.Method == http.MethodGet {
		raw, err := api.system.Get(r.Context(), key)
		if err != nil {
			writeAPIError(w, 500, 1, "设置读取失败")
			return
		}
		writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": map[string]string{"raw": raw}})
		return
	}
	var input struct {
		Expected *string                    `json:"expected"`
		Value    *string                    `json:"value"`
		Patch    map[string]json.RawMessage `json:"patch"`
	}
	if !decodeOrganizationRequest(w, r, &input, "设置格式错误") {
		return
	}
	if input.Expected == nil {
		writeAPIError(w, 400, 400, "缺少原设置")
		return
	}
	var next string
	switch {
	case preferenceType(key) == "list" && input.Value != nil && input.Patch == nil:
		next = *input.Value
	case preferenceType(key) == "object" && input.Value == nil && len(input.Patch) > 0:
		merged := map[string]json.RawMessage{}
		if *input.Expected != "" && (json.Unmarshal([]byte(*input.Expected), &merged) != nil || merged == nil) {
			writeAPIError(w, 400, 400, "已保存的订阅默认设置格式错误")
			return
		}
		for field, value := range input.Patch {
			merged[field] = value
		}
		raw, err := json.Marshal(merged)
		if err != nil {
			writeAPIError(w, 400, 400, "设置格式错误")
			return
		}
		next = string(raw)
	default:
		writeAPIError(w, 400, 400, "设置格式错误")
		return
	}
	if err := checkPreference(key, next); err != nil {
		writeAPIError(w, 400, 400, err.Error())
		return
	}
	err := api.system.Update(r.Context(), key, func(current string) (string, error) {
		if current != *input.Expected {
			return "", errPreferenceChanged
		}
		return next, nil
	})
	if errors.Is(err, errPreferenceChanged) {
		writeAPIError(w, 409, 409, err.Error())
		return
	}
	if err != nil {
		writeAPIError(w, 500, 1, "设置保存失败")
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": map[string]string{"raw": next}})
}

func SystemSettingCommand(ctx context.Context, path, action string, in io.Reader, out io.Writer) error {
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	open := systemconfig.Open
	if action == "read" || action == "list" || action == "web-active" || action == "web-edit" {
		open = systemconfig.OpenReader
	}
	store, err := open((config.Application{Path: path}).UserDatabasePath())
	if err != nil {
		return err
	}
	defer store.Close()
	reply := json.NewEncoder(out)
	switch action {
	case "web-edit", "web-active":
		state, err := readWebCustomization(ctx, store, action == "web-edit")
		if err != nil {
			return err
		}
		if action == "web-edit" {
			return reply.Encode(state)
		}
		return reply.Encode(state.webCustomization)
	case "web-save":
		edit, err := decodeWebScript(in)
		if err != nil {
			return err
		}
		_, failure := saveWebCustomization(ctx, store, edit)
		if failure != nil {
			return reply.Encode(map[string]any{"code": failure.status, "msg": failure.message})
		}
		return reply.Encode(map[string]any{"code": 0, "msg": "保存成功"})
	}
	fields, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	key, _ := fields["key"].(string)
	switch action {
	case "list":
		values, err := store.LegacyValues(ctx)
		if err != nil {
			return err
		}
		return reply.Encode(values)
	case "read":
		value, err := store.LegacyValue(ctx, key)
		if err != nil {
			return err
		}
		return reply.Encode(value)
	case "store":
		// These two catalog entries are maintained internally by the mixed runtime.
		if key == "GoExternalPluginSources" || key == "GoExternalPluginCatalog" {
			raw, err := settingText(fields["value"])
			if err != nil {
				return err
			}
			if err := store.Set(ctx, key, raw); err != nil {
				return err
			}
			return reply.Encode(map[string]any{"code": 0})
		}
		fallthrough
	case "save":
		if failure := saveSystemSetting(ctx, store, key, fields["value"]); failure != nil {
			return reply.Encode(map[string]any{"code": 1, "msg": failure.message})
		}
		return reply.Encode(map[string]any{"code": 0})
	default:
		return errors.New("unknown system setting operation")
	}
}
