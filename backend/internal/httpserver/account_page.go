package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/auth"
	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
)

func accountError(status int, message string) (int, map[string]any) {
	return status, map[string]any{"code": status, "success": false, "msg": message, "message": message}
}

func accountPermissions(value any) ([]string, bool) {
	switch v := value.(type) {
	case nil:
		return nil, true
	case string:
		return strings.Split(v, ","), true
	case []any:
		var items []string
		for _, entry := range v {
			permission, ok := entry.(string)
			if !ok {
				return nil, false
			}
			items = append(items, permission)
		}
		return items, true
	}
	return nil, false
}

func accountUsers(ctx context.Context, service *auth.Service) ([]map[string]any, error) {
	users, err := service.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(users))
	for _, user := range users {
		items = append(items, map[string]any{"id": user.ID, "accountId": strconv.FormatInt(user.ID, 10), "name": user.Name, "pris": user.Permissions})
	}
	return items, nil
}

func accountChange(ctx context.Context, service *auth.Service, operation, name, password string, permissions []string, expectedID int64) (int, map[string]any) {
	data := map[string]any{}
	var err error
	switch operation {
	case "add":
		var user auth.User
		user, err = service.CreateUser(ctx, name, password, permissions)
		if err == nil {
			data = userInfoData(user)
		}
	case "del", "delete":
		err = service.DeleteCurrentUser(ctx, name, expectedID)
	default:
		return accountError(400, "不支持的用户操作")
	}
	switch {
	case err == nil:
		return 200, map[string]any{"code": 0, "success": true, "data": data}
	case errors.Is(err, auth.ErrUserExists):
		return accountError(409, "用户名已存在")
	case errors.Is(err, auth.ErrInvalidUser):
		return accountError(400, "用户名、密码或权限不符合要求")
	case errors.Is(err, auth.ErrUserNotFound):
		return accountError(404, "用户不存在")
	case errors.Is(err, auth.ErrAdministratorImmutable):
		return accountError(400, "配置文件管理员不能在此删除")
	default:
		return accountError(500, "用户操作失败")
	}
}

func accountPageResult(ctx context.Context, service *auth.Service, actor, action string, fields map[string]any) (int, map[string]any) {
	user, err := service.FindUser(ctx, actor)
	if errors.Is(err, auth.ErrUserNotFound) || actor == "" {
		return accountError(401, "登录状态无效或已过期")
	}
	if err != nil {
		return accountError(503, "无法读取当前账户")
	}
	if (action == "get_users" || action == "user_manager") && !service.IsAdministrator(actor) {
		return accountError(403, "仅管理员可以管理用户")
	}
	switch action {
	case "get_users":
		items, err := accountUsers(ctx, service)
		if err != nil {
			return accountError(503, "用户列表读取失败")
		}
		return 200, map[string]any{"code": 0, "result": items}
	case "user_manager":
		name, _ := fields["name"].(string)
		password, _ := fields["password"].(string)
		operation, _ := fields["oper"].(string)
		permissions, ok := accountPermissions(fields["pris"])
		if !ok {
			return accountError(400, "权限无效")
		}
		var expectedID int64
		if value, ok := fields["id"]; ok {
			expectedID, err = strconv.ParseInt(text(value), 10, 64)
			if err != nil || expectedID <= 0 {
				return accountError(400, "用户编号无效")
			}
		}
		return accountChange(ctx, service, operation, name, password, permissions, expectedID)
	case "get_top_menus":
		return 200, map[string]any{"code": 0, "menus": auth.TopMenus()}
	case "get_user_menus":
		menus, err := auth.UserMenus(user.Permissions)
		if err != nil {
			return accountError(500, "菜单读取失败")
		}
		return 200, map[string]any{"code": 0, "menus": menus, "level": 2}
	case "auth_user_level":
		return 200, map[string]any{"code": 0, "success": true, "msg": "认证成功", "message": "认证成功", "data": map[string]any{}}
	}
	return accountError(400, "未知账户操作")
}

func (authentication nativeAuthentication) accountHandler(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims, err := authentication.service.VerifyToken(r.Header.Get("Authorization"))
		if err != nil {
			writeAPIError(w, 401, 401, "登录状态无效或已过期")
			return
		}
		fields, err := decodeBrushFields(r.Body)
		if err != nil {
			writeAPIError(w, 400, 1, "账户数据格式错误")
			return
		}
		status, result := accountPageResult(r.Context(), authentication.service, claims.Username, action, fields)
		writeJSON(w, status, result)
	}
}

// lookup and verify are available only to local session adapters. Neither
// operation returns password hashes. The web router registers only page actions.
func AccountPageCommand(ctx context.Context, path, action string, in io.Reader, out io.Writer) error {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	app, err := config.LoadApplication(path)
	if err != nil {
		return err
	}
	service, err := auth.NewService(app)
	if err != nil {
		return err
	}
	defer service.Close()
	token, _ := fields["token"].(string)
	switch action {
	case "login":
		name, _ := fields["name"].(string)
		password, _ := fields["password"].(string)
		user, token, err := service.Login(ctx, name, password, 2*time.Hour)
		if err != nil {
			return json.NewEncoder(out).Encode(map[string]any{"code": 1, "success": false, "message": "用户名或密码错误"})
		}
		return json.NewEncoder(out).Encode(map[string]any{"code": 0, "success": true, "data": map[string]any{"token": token, "userinfo": userInfoData(user)}})
	case "identify":
		claims, err := service.VerifyToken(token)
		if err != nil {
			return json.NewEncoder(out).Encode(map[string]any{"code": 401})
		}
		return json.NewEncoder(out).Encode(map[string]any{"code": 0, "name": claims.Username})
	case "logout":
		if err := service.RevokeToken(token); err != nil {
			return json.NewEncoder(out).Encode(map[string]any{"code": 1, "success": false})
		}
		return json.NewEncoder(out).Encode(map[string]any{"code": 0, "success": true})
	}
	actor, _ := fields["actor"].(string)
	if action != "lookup" && action != "verify" {
		_, result := accountPageResult(ctx, service, actor, action, fields)
		return json.NewEncoder(out).Encode(result)
	}
	var user auth.User
	name, _ := fields["name"].(string)
	if action == "verify" {
		password, _ := fields["password"].(string)
		user, err = service.Authenticate(ctx, name, password)
		if strconv.FormatInt(user.ID, 10) != text(fields["id"]) {
			err = auth.ErrInvalidCredentials
		}
	} else if value, ok := fields["id"]; ok {
		var id int64
		id, err = strconv.ParseInt(text(value), 10, 64)
		if err == nil {
			user, err = service.FindUserByID(ctx, id)
		}
	} else {
		user, err = service.FindUser(ctx, name)
	}
	if err != nil || user.Name == "" {
		return json.NewEncoder(out).Encode(map[string]any{"code": 1})
	}
	admin := 0
	if user.ID == 0 {
		admin = 1
	}
	return json.NewEncoder(out).Encode(map[string]any{"code": 0, "user": map[string]any{"id": user.ID, "admin": admin, "name": user.Name, "pris": strings.Join(user.Permissions, ","), "level": 2, "search": 1}})
}
