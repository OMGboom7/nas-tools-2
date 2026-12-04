package bus

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/notificationconfig"
)

func InteractiveReplyKind(kind string) bool {
	switch kind {
	case "site_signin_ack", "douban_sync_ack", "transfer_cache_ack", "rss_cache_ack", "system_update_ack", "system_update_result", "subscription_rss_ack", "subscription_rss_result", "subscription_search_ack", "subscription_search_result", "chat_auto_remove_ack", "chat_auto_remove_result", "chat_redo_ack", "chat_redo_result", "chat_sync_ack", "chat_transfer_ack", "chat_sync_review", "chat_sync_result", "chat_transfer_review", "chat_transfer_result":
		return true
	}
	return false
}

// EmitInteractiveReply freezes one authenticated incoming channel and sender.
// Command acknowledgements do not broadcast to every notification recipient.
func EmitInteractiveReply(ctx context.Context, tx *sql.Tx, kind, key, reference, source, user string, channelID int64) error {
	var title, body string
	switch kind {
	case "site_signin_ack":
		title, body = "已收到站点签到请求", "已保存本次 /pts；签到结果按原记录核对"
	case "douban_sync_ack":
		title, body = "已收到豆瓣同步请求", "可在豆瓣同步插件中查看本次同步结果。"
	case "transfer_cache_ack":
		title, body = "已清理转移缓存", ""
	case "rss_cache_ack":
		title, body = "已清理RSS缓存", ""
	case "chat_transfer_ack":
		title = "已收到下载文件转移请求"
	case "chat_sync_ack":
		title = "已收到目录同步请求"
	case "chat_redo_ack":
		title = "已收到重新识别请求"
	case "chat_auto_remove_ack":
		title = "已收到自动删种请求"
	case "subscription_rss_ack":
		title = "已收到 RSS 订阅下载请求"
	case "subscription_search_ack":
		title = "已收到订阅搜索请求"
	case "system_update_ack":
		title, body = "已收到系统更新请求", ""
	default:
		return ErrState
	}
	return emitReply(ctx, tx, kind, key, reference, source, user, channelID, title, body)
}

func EmitChatJobResult(ctx context.Context, tx *sql.Tx, kind, key, source, user string, channelID int64, title, message string) error {
	switch kind {
	case "system_update_result", "subscription_rss_result", "subscription_search_result", "chat_auto_remove_result", "chat_redo_result", "chat_sync_review", "chat_sync_result", "chat_transfer_review", "chat_transfer_result":
		return emitReply(ctx, tx, kind, key, key, source, user, channelID, title, message)
	}
	return ErrState
}

func interactiveChannel(ctx context.Context, tx *sql.Tx, source string, channelID int64) (notificationconfig.Channel, error) {
	c, err := scanChannel(tx.QueryRowContext(ctx, channelsSQL+` WHERE ID=?`, channelID))
	if errors.Is(err, sql.ErrNoRows) || err == nil && (Hash(c) != source || !interactiveDeliveryEnabled(c)) {
		return c, ErrState
	}
	return c, err
}

func CheckInteractiveChannel(ctx context.Context, tx *sql.Tx, source string, channelID int64) error {
	_, err := interactiveChannel(ctx, tx, source, channelID)
	return err
}

func emitReply(ctx context.Context, tx *sql.Tx, kind, key, reference, source, user string, channelID int64, title, body string) error {
	if channelID <= 0 || len(user) == 0 || len(user) > 512 {
		return ErrState
	}
	c, e := interactiveChannel(ctx, tx, source, channelID)
	if e != nil {
		return e
	}
	if e = schema(ctx, tx); e != nil {
		return e
	}
	id := Hash([]string{kind, key})
	now := time.Now().UTC().Format(time.RFC3339Nano)
	result, e := tx.ExecContext(ctx, `INSERT INTO GO_BUSINESS_EVENTS VALUES(?,?,?,?,?,?) ON CONFLICT(ID) DO NOTHING`, id, kind, reference, title, body, now)
	if e != nil {
		return e
	}
	n, e := result.RowsAffected()
	if e != nil || n == 0 {
		return e
	}
	data, _ := json.Marshal(map[string]string{"user_id": user})
	if _, e = tx.ExecContext(ctx, `INSERT INTO GO_BUSINESS_EVENT_DATA VALUES(?,?)`, id, string(data)); e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO GO_NOTIFICATION_DELIVERIES(ID,EVENT_ID,CHANNEL_ID,CHANNEL_NAME,CHANNEL_TYPE,CONFIG_DIGEST,STATE,UPDATED) VALUES(?,?,?,?,?,?,'pending',?)`, Hash([]string{id, fmt.Sprint(c.ID)}), id, c.ID, c.Name, c.Type, Hash(c), now)
	return e
}
