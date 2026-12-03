package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type slackDestination struct {
	client         *http.Client
	token, channel string
}

func (service notificationService) slackDestination(ctx context.Context, config map[string]any, user string) (slackDestination, error) {
	token := strings.TrimSpace(text(config["bot_token"]))
	channelName := strings.TrimSpace(text(config["channel"]))
	if channelName == "" {
		channelName = "全体"
	}
	if token == "" || len(token) > 4096 || strings.ContainsAny(token, "\r\n") || len(channelName) > 256 {
		return slackDestination{}, errors.New("notification channel is not configured")
	}
	client := service.notificationHTTPClient()
	channelID := user
	if channelID == "" {
		var err error
		channelID, err = service.findSlackChannel(ctx, &client, token, channelName)
		if err != nil {
			return slackDestination{}, err
		}
	}
	return slackDestination{client: &client, token: token, channel: channelID}, nil
}

func (service notificationService) sendNativeSlack(ctx context.Context, config map[string]any, title, message, image, clickURL string) (bool, error) {
	return service.sendNativeSlackTo(ctx, config, title, message, image, clickURL, "")
}

func (service notificationService) sendNativeSlackTo(ctx context.Context, config map[string]any, title, message, image, clickURL, user string) (bool, error) {
	dest, err := service.slackDestination(ctx, config, user)
	if err != nil || dest.channel == "" {
		return false, err
	}
	firstTitle, continuation, hasContinuation := strings.Cut(title, "\n")
	if hasContinuation {
		title = firstTitle
		if message == "" {
			message = continuation
		} else {
			message = continuation + "\n" + message
		}
	}
	section := map[string]any{
		"type": "section",
		"text": map[string]any{"type": "mrkdwn", "text": "*" + title + "*\n" + message},
	}
	if image != "" {
		section["accessory"] = map[string]any{"type": "image", "image_url": image, "alt_text": title}
	}
	blocks := []any{section}
	if image != "" && clickURL != "" {
		blocks = append(blocks, map[string]any{
			"type": "actions", "elements": []any{map[string]any{
				"type": "button", "text": map[string]any{"type": "plain_text", "text": "查看详情", "emoji": true},
				"value": "click_me_url", "url": clickURL, "action_id": "actionId-url",
			}},
		})
	}
	return dest.post(ctx, map[string]any{"blocks": blocks})
}

func (service notificationService) findSlackChannel(ctx context.Context, client *http.Client, token, channelName string) (string, error) {
	cursor := ""
	seen := map[string]bool{}
	for page := 0; page < 100; page++ {
		query := url.Values{"limit": {"200"}}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://slack.com/api/conversations.list?"+query.Encode(), nil)
		if err != nil {
			return "", errors.New("notification delivery failed")
		}
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := client.Do(request)
		if err != nil {
			return "", errors.New("notification delivery failed")
		}
		var result struct {
			OK       bool `json:"ok"`
			Channels []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"channels"`
			ResponseMetadata struct {
				NextCursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		decodeErr := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&result)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK || decodeErr != nil || !result.OK {
			return "", nil
		}
		for _, channel := range result.Channels {
			if channel.Name == channelName && channel.ID != "" {
				return channel.ID, nil
			}
		}
		cursor = result.ResponseMetadata.NextCursor
		if cursor == "" {
			return "", nil
		}
		if len(cursor) > 4096 || seen[cursor] {
			return "", nil
		}
		seen[cursor] = true
	}
	return "", nil
}

func (dest slackDestination) post(ctx context.Context, payload map[string]any) (bool, error) {
	payload["channel"] = dest.channel
	body, err := json.Marshal(payload)
	if err != nil {
		return false, errors.New("notification delivery failed")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://slack.com/api/chat.postMessage", bytes.NewReader(body))
	if err != nil {
		return false, errors.New("notification delivery failed")
	}
	request.Header.Set("Authorization", "Bearer "+dest.token)
	request.Header.Set("Content-Type", "application/json")
	response, err := dest.client.Do(request)
	if err != nil {
		return false, errors.New("notification delivery failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return false, nil
	}
	var result struct {
		OK bool `json:"ok"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&result); err != nil {
		return false, nil
	}
	return result.OK, nil
}

type slackMedia struct {
	Title, URL, Type, Stars, Overview, Poster string
}

func SendSlackCommand(ctx context.Context, kind string, in io.Reader) error {
	service := notificationService{client: http.DefaultClient}
	return service.sendSlackCommand(ctx, kind, in)
}

func (service notificationService) sendSlackCommand(ctx context.Context, kind string, in io.Reader) error {
	var msg struct {
		Config                                         map[string]any
		User, Channel, Thread, Title, Text, Image, URL string
		Medias                                         []slackMedia
	}
	reader := &io.LimitedReader{R: in, N: 8 << 20}
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&msg) != nil || decoder.Decode(new(any)) != io.EOF || reader.N == 0 || msg.Config == nil {
		return errors.New("invalid Slack message")
	}
	var ok bool
	var err error
	switch kind {
	case "single":
		if msg.Title == "" && msg.Text == "" {
			return errors.New("empty Slack message")
		}
		ok, err = service.sendNativeSlackTo(ctx, msg.Config, msg.Title, msg.Text, msg.Image, msg.URL, msg.User)
	case "list":
		if len(msg.Medias) == 0 {
			return errors.New("empty Slack media list")
		}
		var dest slackDestination
		dest, err = service.slackDestination(ctx, msg.Config, msg.User)
		if err == nil && dest.channel != "" {
			ok, err = dest.sendList(ctx, msg.Medias)
		}
	case "mention":
		if msg.User == "" || msg.Channel == "" {
			return errors.New("missing Slack mention recipient")
		}
		var dest slackDestination
		dest, err = service.slackDestination(ctx, msg.Config, msg.Channel)
		if err == nil {
			payload := map[string]any{"text": "收到，请稍等... <@" + msg.User + ">"}
			if msg.Thread != "" {
				payload["thread_ts"] = msg.Thread
			}
			ok, err = dest.post(ctx, payload)
		}
	default:
		return errors.New("unknown Slack message")
	}
	if err != nil || !ok {
		return errors.New("Slack delivery failed")
	}
	return nil
}

func (dest slackDestination) sendList(ctx context.Context, items []slackMedia) (bool, error) {
	// A message has room for 50 blocks: the heading, divider, and 24 pairs.
	for first := 0; first < len(items); first += 24 {
		blocks := []any{
			map[string]any{"type": "section", "text": map[string]string{"type": "mrkdwn", "text": fmt.Sprintf("*共找到%d条相关信息，请选择*", len(items))}},
			map[string]string{"type": "divider"},
		}
		for i := first; i < min(first+24, len(items)); i++ {
			m := items[i]
			n := strconv.Itoa(i + 1)
			caption := fmt.Sprintf("%s. *<%s|%s>*\n%s", n, m.URL, m.Title, m.Type)
			if m.Stars != "" {
				caption += "\n" + m.Stars
			}
			section := map[string]any{"type": "section", "text": map[string]string{"type": "mrkdwn", "text": caption + "\n" + m.Overview}}
			if m.Poster != "" {
				section["accessory"] = map[string]string{"type": "image", "image_url": m.Poster, "alt_text": m.Title}
			}
			button := map[string]any{"type": "button", "text": map[string]any{"type": "plain_text", "text": "选择", "emoji": true}, "value": n, "action_id": "actionId-" + n}
			blocks = append(blocks, section, map[string]any{"type": "actions", "elements": []any{button}})
		}
		ok, err := dest.post(ctx, map[string]any{"blocks": blocks})
		if !ok || err != nil {
			return false, err
		}
	}
	return true, nil
}
