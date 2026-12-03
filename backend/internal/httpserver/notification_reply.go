package httpserver

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

var slackReplyRecipient = regexp.MustCompile(`^[UW][A-Z0-9]+$`)

func validReplyRecipient(kind, user string) bool {
	if user == "" || len(user) > 512 || strings.ContainsAny(user, "\x00\r\n") {
		return false
	}
	switch kind {
	case "telegram", "synologychat":
		id, err := strconv.ParseInt(user, 10, 64)
		return err == nil && id > 0
	case "wechat":
		return user != "@all" && !strings.ContainsAny(user, "|;, ")
	case "slack":
		return slackReplyRecipient.MatchString(user)
	default:
		return false
	}
}

func (service notificationService) sendNativeReply(ctx context.Context, kind string, config map[string]any, user, title, message string) (bool, error) {
	if !validReplyRecipient(kind, user) {
		return false, errors.New("invalid original reply recipient")
	}
	switch kind {
	case "telegram":
		copy := map[string]any{}
		for k, v := range config {
			copy[k] = v
		}
		copy["chat_id"] = user
		copy["thread_id"] = ""
		return service.sendNativeTelegram(ctx, copy, title, message, "", "")
	case "wechat":
		return service.sendNativeWeChatTo(ctx, config, title, message, "", "", user)
	case "slack":
		return service.sendNativeSlackTo(ctx, config, title, message, "", "", user)
	case "synologychat":
		id, _ := strconv.ParseInt(user, 10, 64)
		address := text(config["webhook_url"])
		if !validHTTPURL(address) {
			return false, errors.New("invalid original reply endpoint")
		}
		client := service.notificationHTTPClient()
		return postSynologyMessage(ctx, &client, address, id, synologyCaption(title, message, "", ""))
	}
	return false, errors.New("unsupported original reply channel")
}
