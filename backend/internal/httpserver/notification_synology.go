package httpserver

import (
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

func SendSynologyCommand(ctx context.Context, kind string, in io.Reader) error {
	var input struct {
		Config    map[string]any
		Variables struct {
			UserID                  string `json:"user_id"`
			Title, Text, Image, URL string
			Medias                  []struct{ Title, URL, Type, Vote string }
		}
	}
	reader := &io.LimitedReader{R: in, N: 8 << 20}
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || reader.N == 0 {
		return errors.New("invalid Synology Chat input")
	}
	message := input.Variables
	var caption string
	switch kind {
	case "single":
		if message.Title == "" && message.Text == "" {
			return errors.New("empty Synology Chat message")
		}
		caption = synologyCaption(message.Title, message.Text, message.Image, message.URL)
	case "list":
		if message.Title == "" || len(message.Medias) == 0 {
			return errors.New("empty Synology Chat list")
		}
		var body strings.Builder
		fmt.Fprintf(&body, "*%s*", message.Title)
		for i, item := range message.Medias {
			fmt.Fprintf(&body, "\n%d. <%s|%s>\n%s", i+1, item.URL, item.Title, item.Type)
			if item.Vote != "" {
				body.WriteString("，" + item.Vote)
			}
		}
		caption = body.String()
	default:
		return errors.New("unsupported Synology Chat message")
	}
	service := notificationService{client: http.DefaultClient}
	sent, err := service.deliverSynology(ctx, input.Config, message.UserID, caption)
	if err != nil || !sent {
		return errors.New("Synology Chat delivery failed")
	}
	return nil
}

func synologyCaption(title, message, image, clickURL string) string {
	first, rest, multiline := strings.Cut(title, "\n")
	if multiline {
		if message != "" {
			rest += "\n" + message
		}
		title, message = first, rest
	}
	caption := title
	if message != "" {
		caption = "*" + title + "*\n" + strings.ReplaceAll(message, "\n\n", "\n")
	}
	if image != "" && clickURL != "" {
		caption += "\n\n<" + clickURL + "|查看详情>"
	}
	return caption
}

func (service notificationService) sendNativeSynologyChat(ctx context.Context, config map[string]any, title, message, image, clickURL string) (bool, error) {
	return service.deliverSynology(ctx, config, "", synologyCaption(title, message, image, clickURL))
}

func (service notificationService) deliverSynology(ctx context.Context, config map[string]any, user, caption string) (bool, error) {
	address := strings.TrimSpace(text(config["webhook_url"]))
	token := strings.TrimSpace(text(config["token"]))
	if len(address) > 2048 || !validHTTPURL(address) || token == "" || len(token) > 4096 || strings.ContainsAny(token, "\r\n") {
		return false, errors.New("notification channel is not configured")
	}
	client := service.notificationHTTPClient()
	if user != "" {
		id, err := strconv.ParseInt(user, 10, 64)
		if err != nil || id < 1 {
			return false, errors.New("invalid Synology Chat recipient")
		}
		return postSynologyMessage(ctx, &client, address, id, caption)
	}
	users, err := synologyBotUsers(ctx, &client, address, token)
	if err != nil || len(users) == 0 {
		return false, err
	}
	for _, id := range users {
		sent, err := postSynologyMessage(ctx, &client, address, id, caption)
		if err != nil || !sent {
			return false, err
		}
	}
	return true, nil
}

func synologyBotUsers(ctx context.Context, client *http.Client, address, token string) ([]int64, error) {
	parsed, _ := url.Parse(address)
	endpoint := url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: "/webapi/entry.cgi"}
	endpoint.RawQuery = url.Values{"api": {"SYNO.Chat.External"}, "method": {"user_list"}, "version": {"2"}, "token": {token}}.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, errors.New("invalid Synology Chat user list request")
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, errors.New("cannot read Synology Chat user list")
	}
	defer response.Body.Close()
	var result struct {
		Success *bool
		Data    struct {
			Users []struct {
				ID json.Number `json:"user_id"`
			}
		}
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&result) != nil || (result.Success != nil && !*result.Success) {
		return nil, errors.New("cannot read Synology Chat user list")
	}
	var ids []int64
	seen := make(map[int64]bool)
	for _, user := range result.Data.Users {
		id, err := user.ID.Int64()
		if err != nil || id < 1 {
			return nil, errors.New("invalid Synology Chat user list")
		}
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	return ids, nil
}

func postSynologyMessage(ctx context.Context, client *http.Client, address string, user int64, caption string) (bool, error) {
	payload, err := json.Marshal(map[string]any{"text": caption, "user_ids": []int64{user}})
	if err != nil {
		return false, err
	}
	form := url.Values{"payload": {string(payload)}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(form.Encode()))
	if err != nil {
		return false, errors.New("invalid Synology Chat request")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := client.Do(request)
	if err != nil {
		return false, errors.New("Synology Chat delivery failed")
	}
	defer response.Body.Close()
	var result struct {
		Success *bool
		Error   struct{ Code *int }
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&result) != nil {
		return false, nil
	}
	if result.Error.Code != nil && *result.Error.Code != 0 {
		return false, nil
	}
	if result.Success != nil {
		return *result.Success, nil
	}
	return result.Error.Code != nil, nil
}
