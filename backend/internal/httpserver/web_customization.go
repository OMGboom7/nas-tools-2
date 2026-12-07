package httpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

const (
	webScriptKey          = "CustomScript"
	webScriptRevisionKey  = "GoWebCustomizationRevision"
	webScriptLimit        = 1 << 20
	webScriptRequestLimit = 6*webScriptLimit + 2048
)

type webCustomization struct {
	CSS        string `json:"css"`
	JavaScript string `json:"javascript"`
}

type webScriptState struct {
	webCustomization
	Revision string `json:"revision"`
	Active   bool   `json:"active"`
}

type webScriptEdit struct {
	CSS        *string `json:"css"`
	JavaScript *string `json:"javascript"`
	Revision   *string `json:"revision"`
}

func scriptRevision(raw string) string {
	hash := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(hash[:])
}

func readWebCustomization(ctx context.Context, store *systemconfig.Store, editor bool) (webScriptState, error) {
	var state webScriptState
	values, err := store.ReadMany(ctx, []string{webScriptKey, webScriptRevisionKey})
	if err != nil {
		return state, err
	}
	raw := values[webScriptKey]
	state.Revision = scriptRevision(raw)
	state.Active = raw != "" && state.Revision == values[webScriptRevisionKey]
	// Older versions let any signed-in account publish this setting. Keep
	// the old text in the editor until an administrator publishes that revision.
	if raw != "" && (editor || state.Active) {
		if err := json.Unmarshal([]byte(raw), &state.webCustomization); err != nil {
			return webScriptState{}, err
		}
	}
	return state, nil
}

func decodeWebScript(in io.Reader) (webScriptEdit, error) {
	var edit *webScriptEdit
	raw, err := io.ReadAll(io.LimitReader(in, webScriptRequestLimit+1))
	if err != nil || len(raw) > webScriptRequestLimit || json.Unmarshal(raw, &edit) != nil || edit == nil {
		return webScriptEdit{}, errors.New("网页定制格式错误")
	}
	return *edit, nil
}

func saveWebCustomization(ctx context.Context, store *systemconfig.Store, edit webScriptEdit) (webScriptState, *filterFailure) {
	var value webCustomization
	if edit.CSS != nil {
		value.CSS = *edit.CSS
	}
	if edit.JavaScript != nil {
		value.JavaScript = *edit.JavaScript
	}
	if len(value.CSS)+len(value.JavaScript) > webScriptLimit {
		return webScriptState{}, &filterFailure{400, "CSS 和 JavaScript 合计超过 1 MiB"}
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return webScriptState{}, &filterFailure{400, "网页定制格式错误"}
	}
	revision := scriptRevision(string(raw))
	err = store.UpdateMany(ctx, []string{webScriptKey, webScriptRevisionKey}, func(current map[string]string) (map[string]string, error) {
		if edit.Revision != nil && *edit.Revision != scriptRevision(current[webScriptKey]) {
			return nil, errPreferenceChanged
		}
		return map[string]string{webScriptKey: string(raw), webScriptRevisionKey: revision}, nil
	})
	if errors.Is(err, errPreferenceChanged) {
		return webScriptState{}, &filterFailure{409, err.Error()}
	}
	if err != nil {
		return webScriptState{}, &filterFailure{500, "网页定制保存失败"}
	}
	return webScriptState{webCustomization: value, Revision: revision, Active: true}, nil
}

func (api configurationAPI) webCustomization(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	const runtime = "/api/v1/config/web-customization/active"
	editor := r.URL.Path != runtime
	if editor {
		if !api.requireAdministrator(w, r) {
			return
		}
	} else if _, err := api.authentication.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
		writeAPIError(w, 401, 401, "登录状态无效或已过期")
		return
	}
	if r.Method == http.MethodGet {
		state, err := readWebCustomization(r.Context(), api.system, editor)
		if err != nil {
			writeAPIError(w, 500, 1, "网页定制读取失败")
			return
		}
		var data any = state
		if !editor {
			data = state.webCustomization
		}
		writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": data})
		return
	}
	edit, err := decodeWebScript(r.Body)
	if err != nil {
		writeAPIError(w, 400, 400, err.Error())
		return
	}
	classic := r.URL.Path == "/do"
	if !classic && (edit.CSS == nil || edit.JavaScript == nil || edit.Revision == nil) {
		writeAPIError(w, 400, 400, "请提交两项内容及原版本")
		return
	}
	state, failure := saveWebCustomization(r.Context(), api.system, edit)
	if failure != nil {
		writeAPIError(w, failure.status, failure.status, failure.message)
		return
	}
	if classic {
		writeJSON(w, 200, map[string]any{"code": 0, "msg": "保存成功"})
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": state})
}

// The generic settings form sends either a JSON string or an object.
func saveWebSettingValue(ctx context.Context, store *systemconfig.Store, value any) *filterFailure {
	raw, err := settingText(value)
	if err != nil {
		return &filterFailure{400, "网页定制格式错误"}
	}
	edit, err := decodeWebScript(strings.NewReader(raw))
	if err != nil {
		return &filterFailure{400, err.Error()}
	}
	_, failure := saveWebCustomization(ctx, store, edit)
	return failure
}
