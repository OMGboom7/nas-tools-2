package httpserver

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/auth"
)

type nativeAuthentication struct {
	service *auth.Service
	images  *mediaImageProxy
}

func (authentication nativeAuthentication) login(response http.ResponseWriter, request *http.Request) {
	request.Body = http.MaxBytesReader(response, request.Body, 16<<10)
	if err := request.ParseForm(); err != nil {
		writeAPIError(response, http.StatusBadRequest, 1, "登录请求格式不正确")
		return
	}
	username := strings.TrimSpace(request.Form.Get("username"))
	password := request.Form.Get("password")
	if username == "" || password == "" || len(username) > 128 || len(password) > 1024 {
		writeAPIError(response, http.StatusUnauthorized, 1, "用户名或密码错误")
		return
	}
	user, token, err := authentication.service.Login(request.Context(), username, password, 2*time.Hour)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) {
			writeAPIError(response, http.StatusUnauthorized, 1, "用户名或密码错误")
			return
		}
		writeAPIError(response, http.StatusInternalServerError, 1, "用户数据读取失败")
		return
	}
	if authentication.images != nil {
		authentication.images.setImageCookie(response, request, token, classicImageCookie, classicImagePath)
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"code": 0, "success": true,
		"data": map[string]any{
			"token": token,
			"userinfo": map[string]any{
				"userid": user.ID, "username": user.Name, "userpris": user.Permissions,
			},
		},
	})
}

func (authentication nativeAuthentication) logout(response http.ResponseWriter, request *http.Request) {
	token := request.Header.Get("Authorization")
	if err := authentication.service.RevokeToken(token); err != nil {
		if errors.Is(err, auth.ErrInvalidToken) {
			writeAPIError(response, 401, 401, "登录状态无效或已过期")
		} else {
			writeAPIError(response, 503, 1, "退出登录失败")
		}
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"code": 0, "success": true, "data": map[string]any{}})
}

func (authentication nativeAuthentication) userInfo(response http.ResponseWriter, request *http.Request) {
	claims, err := authentication.service.VerifyToken(request.Header.Get("Authorization"))
	if err != nil {
		writeAPIError(response, http.StatusUnauthorized, 401, "登录状态无效或已过期")
		return
	}
	request.Body = http.MaxBytesReader(response, request.Body, 8<<10)
	if err := request.ParseForm(); err != nil {
		writeAPIError(response, http.StatusBadRequest, 1, "请求格式不正确")
		return
	}
	username := strings.TrimSpace(request.Form.Get("username"))
	if username == "" {
		username = claims.Username
	}
	if username != claims.Username && !authentication.service.IsAdministrator(claims.Username) {
		writeAPIError(response, http.StatusForbidden, 403, "无权查看其他用户")
		return
	}
	user, err := authentication.service.FindUser(request.Context(), username)
	if err != nil {
		if errors.Is(err, auth.ErrUserNotFound) {
			writeAPIError(response, http.StatusNotFound, 1, "用户名不正确")
			return
		}
		writeAPIError(response, http.StatusInternalServerError, 1, "用户数据读取失败")
		return
	}
	if authentication.images != nil {
		authentication.images.setImageCookie(response, request, request.Header.Get("Authorization"), classicImageCookie, classicImagePath)
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"code": 0, "success": true,
		"data": userInfoData(user),
	})
}

func (authentication nativeAuthentication) userList(response http.ResponseWriter, request *http.Request) {
	claims, err := authentication.service.VerifyToken(request.Header.Get("Authorization"))
	if err != nil || !authentication.service.IsAdministrator(claims.Username) {
		writeAPIError(response, http.StatusForbidden, 403, "仅管理员可以管理用户")
		return
	}
	items, err := accountUsers(request.Context(), authentication.service)
	if err != nil {
		writeAPIError(response, http.StatusInternalServerError, 1, "用户列表读取失败")
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"code": 0, "success": true, "message": "",
		"data": map[string]any{"result": items},
	})
}

func (authentication nativeAuthentication) manageUser(response http.ResponseWriter, request *http.Request) {
	claims, err := authentication.service.VerifyToken(request.Header.Get("Authorization"))
	if err != nil || !authentication.service.IsAdministrator(claims.Username) {
		writeAPIError(response, http.StatusForbidden, 403, "仅管理员可以管理用户")
		return
	}
	request.Body = http.MaxBytesReader(response, request.Body, 32<<10)
	if err := request.ParseForm(); err != nil {
		writeAPIError(response, http.StatusBadRequest, 1, "请求格式不正确")
		return
	}
	operation := strings.TrimSpace(request.Form.Get("oper"))
	username := strings.TrimSpace(request.Form.Get("name"))
	status, result := accountChange(request.Context(), authentication.service, operation, username, request.Form.Get("password"), splitFormList(request.Form["pris"]), 0)
	if status != 200 {
		writeAPIError(response, status, 1, result["message"].(string))
		return
	}
	writeJSON(response, status, result)
}

func (authentication nativeAuthentication) authorizeUser(response http.ResponseWriter, request *http.Request) {
	claims, err := authentication.service.VerifyToken(request.Header.Get("Authorization"))
	if err != nil {
		writeAPIError(response, 401, 401, "登录状态无效或已过期")
		return
	}
	status, result := accountPageResult(request.Context(), authentication.service, claims.Username, "auth_user_level", nil)
	writeJSON(response, status, result)
}

func userInfoData(user auth.User) map[string]any {
	return map[string]any{"userid": user.ID, "username": user.Name, "userpris": user.Permissions}
}

func splitFormList(values []string) []string {
	items := make([]string, 0, len(values))
	for _, value := range values {
		items = append(items, strings.Split(value, ",")...)
	}
	return items
}

func (authentication nativeAuthentication) protectAPI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		// Public integration routes apply their own original API-key policy,
		// including keys containing dots. A JWT never substitutes for that key.
		if request.Method == http.MethodPost && request.URL.Path == "/subscribe" || request.Method == http.MethodGet && request.URL.Path == "/ical" || request.URL.Path == "/api/v1/service/mediainfo" || mediaWebhookPath(request.URL.Path) ||
			request.Method == http.MethodGet && request.URL.Path == "/api/v1/site/statistics" {
			next.ServeHTTP(response, request)
			return
		}
		token := request.Header.Get("Authorization")
		if isMigratedProtectedPath(request.URL.Path) {
			if _, err := authentication.service.VerifyToken(token); err != nil {
				writeAPIError(response, http.StatusUnauthorized, 401, "登录状态无效或已过期")
				return
			}
		} else if strings.Count(token, ".") == 2 {
			// Unknown routes can still be public webhooks or API-key endpoints, so
			// only validate them when the caller actually supplied a JWT.
			if _, err := authentication.service.VerifyToken(token); err != nil {
				writeAPIError(response, http.StatusUnauthorized, 401, "登录状态无效或已过期")
				return
			}
		}
		requiredPermission := ""
		if requiresSubscriptionPermission(request) {
			requiredPermission = "订阅管理"
		}
		if requiresDownloadPermission(request) {
			requiredPermission = "下载管理"
		}
		if requiredPermission != "" && !authentication.requirePermission(response, request, requiredPermission) {
			return
		}
		next.ServeHTTP(response, request)
	})
}

func (authentication nativeAuthentication) requirePermission(response http.ResponseWriter, request *http.Request, requiredPermission string) bool {
	claims, err := authentication.service.VerifyToken(request.Header.Get("Authorization"))
	if err != nil {
		writeAPIError(response, 401, 401, "登录状态无效或已过期")
		return false
	}
	user, err := authentication.service.FindUser(request.Context(), claims.Username)
	if err != nil {
		status := 503
		if errors.Is(err, auth.ErrUserNotFound) {
			status = 401
		}
		writeAPIError(response, status, status, "无法核实当前"+requiredPermission+"权限")
		return false
	}
	allowed := false
	for _, permission := range user.Permissions {
		allowed = allowed || permission == requiredPermission
	}
	if !allowed {
		writeAPIError(response, 403, 403, "需要"+requiredPermission+"权限")
		return false
	}
	return true
}

// Apply at the HTTP boundary so both modern and legacy mutation routes share
// current account permissions. Internal scheduled operations keep their own
// explicit authorities; readonly POST list/metadata routes are not mutations.
func requiresSubscriptionPermission(request *http.Request) bool {
	if request.Method != "POST" && request.Method != "PUT" && request.Method != "DELETE" {
		return false
	}
	path := request.URL.Path
	if path == "/api/v1/subscriptions" || strings.HasPrefix(path, "/api/v1/subscriptions/") {
		return true
	}
	switch path {
	case "/api/v1/rss/update", "/api/v1/rss/delete", "/api/v1/rss/parser/update", "/api/v1/rss/parser/delete", "/api/v1/rss/item/set":
		return true
	}
	if request.Method == "POST" {
		for _, action := range []string{"add", "delete", "redo", "history/delete", "cache/delete", "search"} {
			if path == "/api/v1/subscribe/"+action {
				return true
			}
		}
	}
	return false
}

func requiresDownloadPermission(request *http.Request) bool {
	if request.Method != "POST" && request.Method != "PUT" && request.Method != "DELETE" {
		return false
	}
	if request.URL.Path == "/api/v1/rss/item/download" || strings.HasPrefix(request.URL.Path, "/api/v1/downloads/") {
		return true
	}
	for _, action := range []string{"start", "stop", "remove", "search", "magnet", "torrent", "link"} {
		if request.URL.Path == "/api/v1/download/"+action {
			return true
		}
	}
	return false
}

func isMigratedProtectedPath(path string) bool {
	if path == "/api/v1/service/name/test" {
		return true
	}
	if path == "/api/v1/dashboard/image" || path == "/api/v1/user/login" {
		return false
	}
	for _, exact := range []string{"/api/v1/site/list", "/api/v1/site/info", "/api/v1/site/update", "/api/v1/site/delete", "/api/v1/site/test", "/api/v1/site/indexers", "/api/v1/site/resources", "/api/v1/message/client/info", "/api/v1/message/client/options", "/api/v1/message/client/update", "/api/v1/message/client/status", "/api/v1/message/client/delete", "/api/v1/message/client/test", "/api/v1/message/custom/send", "/api/v1/subscribe/movie/date", "/api/v1/subscribe/tv/date", "/api/v1/subscribe/info", "/api/v1/subscribe/movie/list", "/api/v1/subscribe/tv/list", "/api/v1/subscribe/history", "/api/v1/library/space", "/api/v1/library/mediaserver/statistics", "/api/v1/library/mediaserver/latest", "/api/v1/library/mediaserver/resume"} {
		if path == exact {
			return true
		}
	}
	if path == "/api/v1/subscribe/add" || path == "/api/v1/subscribe/delete" || path == "/api/v1/subscribe/redo" || path == "/api/v1/subscribe/history/delete" || path == "/api/v1/subscribe/cache/delete" {
		return true
	}
	for _, prefix := range []string{
		"/api/v1/site-statistics", "/api/v1/site/statistics/activity", "/api/v1/site/statistics/history", "/api/v1/site/statistics/seedinfo", "/api/v1/cookie-cloud", "/api/v1/torrent-mark", "/api/v1/torrent-transfer", "/api/v1/torrent-remover", "/api/v1/backup",
		"/api/v1/dashboard", "/api/v1/search/resources", "/api/v1/downloads",
		"/api/v1/subscriptions", "/api/v1/discovery", "/api/v1/sites",
		"/api/v1/services", "/api/v1/notifications", "/api/v1/plugins", "/api/v1/plugin", "/api/v1/media-webhooks", "/api/v1/event-webhooks", "/api/v1/speed-limiter", "/api/v1/media-sync-delete", "/api/v1/movie-like",
		"/api/v1/system/logout", "/api/v1/system/path", "/api/v1/system/version", "/api/v1/service/network/test", "/api/v1/service/rule/test", "/api/v1/service/rule/groups", "/api/v1/media/info", "/api/v1/media/search", "/api/v1/media/category/list", "/api/v1/media/tv/seasons", "/api/v1/media/subtitle/download", "/api/v1/organization/history/list", "/api/v1/organization/history/statistics",
		"/api/v1/user",
		"/api/v1/words",
		"/api/v1/config",
		"/api/v1/download",
		"/api/v1/rss",
	} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}
