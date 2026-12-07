package httpserver

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

type configurationAPI struct {
	store          *config.Store
	authentication *nativeAuthentication
	path           string
	system         *systemconfig.Store
}

func (api configurationAPI) info(response http.ResponseWriter, request *http.Request) {
	if !api.requireAdministrator(response, request) {
		return
	}
	snapshot, err := api.store.Snapshot()
	if err != nil {
		writeAPIError(response, http.StatusInternalServerError, 1, "配置读取失败")
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"code": 0, "success": true, "data": snapshot})
}

func (api configurationAPI) update(response http.ResponseWriter, request *http.Request) {
	if !api.requireAdministrator(response, request) {
		return
	}
	items, err := decodeConfigurationItems(response, request)
	if err != nil {
		writeAPIError(response, http.StatusBadRequest, 400, err.Error())
		return
	}
	preview, err := applyConfiguration(api.store, api.path, items)
	if err != nil {
		writeConfigurationError(response, err)
		return
	}
	if !preview {
		if err := api.authentication.service.RefreshConfiguration(); err != nil {
			writeAPIError(response, 500, 1, "配置已保存，但认证配置重载失败")
			return
		}
	}
	writeJSON(response, http.StatusOK, map[string]any{"code": 0, "success": true, "data": map[string]any{}})
}

func (api configurationAPI) updateDirectory(response http.ResponseWriter, request *http.Request) {
	if !api.requireAdministrator(response, request) {
		return
	}
	request.Body = http.MaxBytesReader(response, request.Body, 32<<10)
	fields, err := directoryFields(request)
	if err != nil {
		writeAPIError(response, http.StatusBadRequest, 400, "目录配置格式错误")
		return
	}
	if request.URL.Path == "/do" {
		err = updateLibraryDirectory(api.store, fields)
	} else {
		// Other REST clients also edit list-valued directory settings outside the media library.
		err = api.store.UpdateDirectory(strings.TrimSpace(request.Form.Get("oper")), strings.TrimSpace(request.Form.Get("key")), request.Form.Get("value"), request.Form.Get("replace_value"))
	}
	if err != nil {
		writeAPIError(response, http.StatusBadRequest, 400, err.Error())
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"code": 0, "success": true, "data": map[string]any{}})
}

func (api configurationAPI) requireAdministrator(response http.ResponseWriter, request *http.Request) bool {
	claims, err := api.authentication.service.VerifyToken(request.Header.Get("Authorization"))
	if err != nil {
		writeAPIError(response, http.StatusUnauthorized, 401, "登录状态无效或已过期")
		return false
	}
	if !api.authentication.service.IsAdministrator(claims.Username) {
		writeAPIError(response, http.StatusForbidden, 403, "仅管理员可以修改系统配置")
		return false
	}
	return true
}

func decodeConfigurationItems(response http.ResponseWriter, request *http.Request) (map[string]any, error) {
	request.Body = http.MaxBytesReader(response, request.Body, 1<<20)
	var input io.Reader = request.Body
	web := request.URL.Path == "/do"
	if !web && !strings.Contains(request.Header.Get("Content-Type"), "application/json") {
		if request.ParseForm() != nil {
			return nil, errors.New("配置项格式错误")
		}
		input = strings.NewReader(request.Form.Get("items"))
		web = true
	}
	return configurationFields(input, web)
}

func configurationFields(input io.Reader, flat bool) (map[string]any, error) {
	decoder := json.NewDecoder(input)
	decoder.UseNumber()
	var items map[string]any
	if err := decoder.Decode(&items); err != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("配置项格式错误")
	}
	if !flat {
		items, _ = items["items"].(map[string]any)
	}
	if len(items) == 0 {
		return nil, errors.New("缺少配置项")
	}
	return items, nil
}

func normalizeSensitiveConfiguration(items map[string]any) error {
	if value, exists := items["app.login_user"]; exists {
		name, ok := value.(string)
		if !ok || strings.TrimSpace(name) == "" || len(name) > 128 {
			return errors.New("管理用户名无效")
		}
	}
	if value, exists := items["app.login_password"]; exists {
		password, ok := value.(string)
		if !ok || password == "" || len(password) > 1024 {
			return errors.New("登录密码无效")
		}
		if !strings.HasPrefix(password, "[hash]") {
			hash, err := config.HashAdminPassword(password)
			if err != nil {
				return errors.New("登录密码加密失败")
			}
			items["app.login_password"] = hash
		}
	}
	if value, exists := items["security.api_key"]; exists {
		secret, ok := value.(string)
		if !ok || strings.TrimSpace(secret) == "" {
			return errors.New("API 密钥不能为空")
		}
	}
	if value, exists := items["app.proxies"]; exists {
		if byScheme, ok := value.(map[string]any); ok {
			for _, v := range byScheme {
				if v != nil {
					if _, valid := v.(string); !valid {
						return errors.New("代理配置格式错误")
					}
				}
			}
			return nil
		}
		proxy, ok := value.(string)
		if !ok {
			return errors.New("代理配置格式错误")
		}
		if proxy == "" {
			items["app.proxies"] = map[string]any{"http": nil, "https": nil}
		} else {
			if !strings.HasPrefix(proxy, "http") && !strings.HasPrefix(proxy, "sock") {
				proxy = "http://" + proxy
			}
			items["app.proxies"] = map[string]any{"http": proxy, "https": proxy}
		}
	}
	return nil
}
