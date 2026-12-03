package httpserver

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

func (service notificationService) sendNativeReply(ctx context.Context, kind string, config map[string]any, user, title, message string) (bool, error) {
	if user == "" || len(user) > 512 || strings.ContainsAny(user, "\x00\r\n") {
		return false, errors.New("invalid original reply recipient")
	}
	switch kind {
	case "telegram":
		if id, e := strconv.ParseInt(user, 10, 64); e != nil || id <= 0 {
			return false, errors.New("invalid original Telegram recipient")
		}
		copy := map[string]any{}
		for k, v := range config {
			copy[k] = v
		}
		copy["chat_id"] = user
		copy["thread_id"] = ""
		return service.sendNativeTelegram(ctx, copy, title, message, "", "")
	case "wechat":
		if user == "@all" || strings.ContainsAny(user, "|;, ") {
			return false, errors.New("invalid original WeChat recipient")
		}
		return service.sendNativeWeChatTo(ctx, config, title, message, "", "", user)
	case "slack":
		if !regexp.MustCompile(`^[UW][A-Z0-9]+$`).MatchString(user) {
			return false, errors.New("invalid original Slack recipient")
		}
		return service.sendNativeSlackTo(ctx, config, title, message, "", "", user)
	case "synologychat":
		id, e := strconv.ParseInt(user, 10, 64)
		if e != nil || id <= 0 {
			return false, errors.New("invalid original reply recipient")
		}
		address := text(config["webhook_url"])
		if !validHTTPURL(address) {
			return false, errors.New("invalid original reply endpoint")
		}
		client := service.notificationHTTPClient()
		return postSynologyMessage(ctx, &client, address, id, synologyCaption(title, message, "", ""))
	}
	return false, errors.New("unsupported original reply channel")
}
