package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/notificationconfig"
)

func parseLegacyNotificationForm(response http.ResponseWriter, request *http.Request) bool {
	if _, ok := requireServiceToken(response, request); !ok {
		return false
	}
	request.Body = http.MaxBytesReader(response, request.Body, 1<<20)
	if err := request.ParseForm(); err != nil {
		writeAPIError(response, http.StatusBadRequest, 400, "invalid notification request")
		return false
	}
	return true
}

func legacyNotificationID(raw string, allowEmpty bool) (int64, bool) {
	raw = strings.TrimSpace(raw)
	if allowEmpty && (raw == "" || raw == "0") {
		return 0, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	return id, err == nil && id > 0
}

func legacyNotificationFlag(raw string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "on":
		return 1, true
	case "0", "false", "off", "":
		return 0, true
	default:
		return 0, false
	}
}

func (service notificationService) channelInfo(ctx context.Context, fields url.Values) (int, map[string]any) {
	cid := strings.TrimSpace(fields.Get("cid"))
	if cid != "" && cid != "0" {
		id, err := strconv.ParseInt(cid, 10, 64)
		if err != nil || id < 1 {
			return notificationFailure(http.StatusBadRequest, "invalid notification channel id")
		}
		item, err := service.store.Get(ctx, id)
		if errors.Is(err, notificationconfig.ErrNotFound) {
			return 200, map[string]any{"code": 0, "detail": nil}
		}
		if err != nil {
			return notificationFailure(http.StatusBadGateway, "notification channels are unavailable")
		}
		record, err := nativeNotificationRecord(item)
		if err != nil {
			return notificationFailure(http.StatusBadGateway, "notification configuration is invalid")
		}
		return 200, map[string]any{"code": 0, "detail": record}
	}
	result, err := service.channelRecords(ctx)
	if err != nil {
		return notificationFailure(http.StatusBadGateway, "notification channels are unavailable")
	}
	return 200, map[string]any{"code": 0, "detail": legacyPayload(result)["detail"]}
}

func (service notificationService) channelUpdate(ctx context.Context, fields url.Values) (int, map[string]any) {
	id, ok := legacyNotificationID(fields.Get("cid"), true)
	name := strings.TrimSpace(fields.Get("name"))
	ctype := strings.ToLower(strings.TrimSpace(fields.Get("type")))
	interactive, interactiveOK := legacyNotificationFlag(fields.Get("interactive"))
	enabled, enabledOK := legacyNotificationFlag(fields.Get("enabled"))
	if !ok || name == "" || len(name) > 80 || strings.ContainsAny(name, "\r\n\t") || notificationTypeLabels[ctype] == "" || !interactiveOK || !enabledOK || interactive != 0 && !interactiveNotificationTypes[ctype] {
		return notificationFailure(http.StatusBadRequest, "invalid notification channel")
	}
	configuration := fields.Get("config")
	var parsed map[string]any
	if len(configuration) > 65536 || json.Unmarshal([]byte(configuration), &parsed) != nil || parsed == nil {
		return notificationFailure(http.StatusBadRequest, "invalid notification configuration")
	}
	events := fields["switchs"]
	if events == nil {
		events = []string{}
	}
	if len(events) == 1 && strings.HasPrefix(strings.TrimSpace(events[0]), "[") {
		if json.Unmarshal([]byte(events[0]), &events) != nil {
			return notificationFailure(http.StatusBadRequest, "invalid notification events")
		}
	}
	allowed := make(map[string]bool, len(notificationEvents))
	for _, event := range notificationEvents {
		allowed[event.ID] = true
	}
	if len(events) > len(notificationEvents) {
		return notificationFailure(http.StatusBadRequest, "invalid notification events")
	}
	for _, event := range events {
		if !allowed[event] {
			return notificationFailure(http.StatusBadRequest, "invalid notification events")
		}
	}
	eventsJSON, _ := json.Marshal(events)
	_, err := service.store.SaveLegacy(ctx, notificationconfig.Channel{
		ID: id, Name: name, Type: ctype, Config: configuration, Switches: string(eventsJSON),
		Interactive: interactive, Enabled: enabled,
	})
	if err != nil {
		return notificationMutationFailure(err)
	}
	return 200, map[string]any{"code": 0}
}

func (service notificationService) channelStatus(ctx context.Context, fields url.Values) (int, map[string]any) {
	id, ok := legacyNotificationID(fields.Get("cid"), false)
	flag := fields.Get("flag")
	checked, checkedOK := legacyNotificationFlag(fields.Get("checked"))
	if !ok || !checkedOK || flag != "interactive" && flag != "enable" {
		return notificationFailure(http.StatusBadRequest, "invalid notification status")
	}
	if flag == "interactive" && checked != 0 {
		channel, err := service.store.Get(ctx, id)
		if err != nil {
			return notificationMutationFailure(err)
		}
		if !interactiveNotificationTypes[channel.Type] {
			return notificationFailure(http.StatusBadRequest, "notification channel does not support interaction")
		}
	}
	if err := service.store.SetStatus(ctx, id, flag == "interactive", checked != 0); err != nil {
		return notificationMutationFailure(err)
	}
	return 200, map[string]any{"code": 0}
}

func (service notificationService) channelDelete(ctx context.Context, fields url.Values) (int, map[string]any) {
	id, ok := legacyNotificationID(fields.Get("cid"), false)
	if !ok {
		return notificationFailure(http.StatusBadRequest, "invalid notification channel id")
	}
	if err := service.store.Delete(ctx, id); err != nil {
		return notificationMutationFailure(err)
	}
	return 200, map[string]any{"code": 0}
}

func (service notificationService) channelTest(ctx context.Context, fields url.Values) (int, map[string]any) {
	ctype := strings.ToLower(strings.TrimSpace(fields.Get("type")))
	configuration := fields.Get("config")
	var parsed map[string]any
	if len(configuration) > 65536 || json.Unmarshal([]byte(configuration), &parsed) != nil || parsed == nil {
		return notificationFailure(http.StatusBadRequest, "invalid notification configuration")
	}
	if !nativeNotificationDeliverySupported(ctype) {
		return notificationFailure(http.StatusNotImplemented, "notification channel test is not migrated")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	sent, _ := service.sendNativeNotification(ctx, ctype, parsed, "测试", "这是一条测试消息", "", "https://github.com/0xforee/nas-tools")
	code := 1
	if sent {
		code = 0
	}
	return 200, map[string]any{"code": code}
}

func (service notificationService) channelMessage(ctx context.Context, fields url.Values, plugin bool) (int, map[string]any) {
	input := customMessageRequest{
		Title: strings.TrimSpace(fields.Get("title")), Text: fields.Get("text"),
		Image: strings.TrimSpace(fields.Get("image")), ChannelIDs: fields["message_clients"],
	}
	if input.Title == "" || len(input.Title) > 200 || strings.ContainsAny(input.Title, "\r\n\x00") || len(input.Text) > 10000 || strings.ContainsRune(input.Text, '\x00') || input.Image != "" && (len(input.Image) > 2048 || !validHTTPURL(input.Image)) {
		return notificationFailure(http.StatusBadRequest, "invalid custom message")
	}
	if plugin {
		return service.deliverPluginMessage(ctx, input)
	}
	ids, message := validateCustomMessageChannelIDs(input.ChannelIDs)
	if message != "" {
		return notificationFailure(http.StatusBadRequest, message)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return service.deliverCustomMessage(ctx, input, ids)
}

// Plugin broadcasts always enter the message center. An invalid receiver
// cannot prevent other opted-in channels from receiving the event.
func (service notificationService) deliverPluginMessage(ctx context.Context, input customMessageRequest) (int, map[string]any) {
	channels, err := service.store.List(ctx)
	if err != nil {
		return notificationFailure(502, "无法读取通知渠道")
	}
	if err := service.store.AddSystemMessage(ctx, input.Title, input.Text); err != nil {
		return notificationFailure(503, "系统消息写入失败")
	}
	failed := false
	for _, ch := range channels {
		if ch.Enabled == 0 || ch.Switches == "" {
			continue
		}
		var events []string
		if err := json.Unmarshal([]byte(ch.Switches), &events); err != nil {
			failed = true
			continue
		}
		if !slices.Contains(events, "custom_message") {
			continue
		}
		record, err := nativeNotificationRecord(ch)
		if err != nil {
			failed = true
			continue
		}
		sent, err := service.sendNativeNotification(ctx, ch.Type, objectValue(record["config"]), input.Title, input.Text, input.Image, "")
		if err != nil || !sent {
			failed = true
		}
	}
	if failed {
		return notificationFailure(502, "插件消息已写入消息中心，部分渠道未确认送达")
	}
	return 200, map[string]any{"code": 0}
}

func notificationMutationFailure(err error) (int, map[string]any) {
	if errors.Is(err, notificationconfig.ErrNotFound) {
		return notificationFailure(404, "notification channel not found")
	}
	return notificationFailure(502, "notification channel could not be saved")
}

func notificationFailure(status int, message string) (int, map[string]any) {
	return status, map[string]any{"code": status, "success": false, "message": message}
}
