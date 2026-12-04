package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/auth"
	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/notificationconfig"
)

var notificationPageOperations = map[string]func(notificationService, context.Context, url.Values) (int, map[string]any){
	"get_message_client":    notificationService.channelInfo,
	"update_message_client": notificationService.channelUpdate,
	"check_message_client":  notificationService.channelStatus,
	"delete_message_client": notificationService.channelDelete,
	"test_message_client":   notificationService.channelTest,
	"send_custom_message": func(s notificationService, ctx context.Context, f url.Values) (int, map[string]any) {
		return s.channelMessage(ctx, f, false)
	},
	"send_plugin_message": func(s notificationService, ctx context.Context, f url.Values) (int, map[string]any) {
		return s.channelMessage(ctx, f, true)
	},
}

func (s notificationService) channelForm(command string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !parseLegacyNotificationForm(w, r) {
			return
		}
		status, reply := notificationPageOperations[command](s, r.Context(), r.Form)
		w.Header().Set("Cache-Control", "private, no-store")
		writeJSON(w, status, reply)
	}
}

// The original editor posts JSON with scalar flags, either numeric or string
// IDs, and either a list of switches or a JSON-encoded list.
func (s notificationService) runChannelPage(ctx context.Context, command string, in io.Reader) (int, map[string]any) {
	values, err := decodeBrushFields(in)
	if err != nil {
		return notificationFailure(400, "通知操作参数格式无效")
	}
	f := url.Values{}
	for key, value := range values {
		if value == nil {
			continue
		}
		list, isList := value.([]any)
		if !isList {
			list = []any{value}
		} else if key != "switchs" && key != "message_clients" {
			return notificationFailure(400, "通知字段不接受列表")
		}
		for _, v := range list {
			switch v.(type) {
			case string, json.Number, bool:
				if (key == "switchs" || key == "message_clients") && text(v) == "" {
					continue
				}
				f.Add(key, text(v))
			default:
				return notificationFailure(400, "通知字段格式无效")
			}
		}
	}
	if command == "send_custom_message" && len(f["message_clients"]) == 0 {
		return 200, map[string]any{"code": 1, "msg": "未选择消息服务"}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return notificationPageOperations[command](s, ctx, f)
}

func (s notificationService) channelPage(a *nativeAuthentication, command string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		claims, err := a.service.VerifyToken(r.Header.Get("Authorization"))
		if err != nil {
			writeAPIError(w, 401, 401, "登录状态无效或已过期")
			return
		}
		user, err := a.service.FindUser(r.Context(), claims.Username)
		if errors.Is(err, auth.ErrUserNotFound) {
			writeAPIError(w, 401, 401, "当前账户不可用")
			return
		}
		if err != nil {
			writeAPIError(w, 503, 503, "无法核实系统设置权限")
			return
		}
		if !slices.Contains(user.Permissions, "系统设置") {
			writeAPIError(w, 403, 403, "需要系统设置权限")
			return
		}
		status, reply := s.runChannelPage(r.Context(), command, r.Body)
		writeJSON(w, status, reply)
	}
}

func NotificationPageCommand(ctx context.Context, path, command string, in io.Reader, out io.Writer) error {
	if notificationPageOperations[command] == nil {
		return errors.New("未知通知操作")
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	db, err := notificationconfig.Open((config.Application{Path: path}).UserDatabasePath())
	if err != nil {
		return err
	}
	defer db.Close()
	s := notificationService{client: http.DefaultClient, store: db, config: config.NewStore(path)}
	_, reply := s.runChannelPage(ctx, command, in)
	return json.NewEncoder(out).Encode(reply)
}
