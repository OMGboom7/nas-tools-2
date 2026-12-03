package httpserver

import (
	"bufio"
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
	"time"
)

type wechatSender struct {
	client                        http.Client
	base, corpID, secret, agentID string
	token                         string
	expires                       time.Time
}

func (service notificationService) wechatSender(config map[string]any) (*wechatSender, error) {
	sender := &wechatSender{
		client:  service.notificationHTTPClient(),
		base:    "https://qyapi.weixin.qq.com",
		corpID:  strings.TrimSpace(text(config["corpid"])),
		secret:  strings.TrimSpace(text(config["corpsecret"])),
		agentID: strings.TrimSpace(text(config["agentid"])),
	}
	if sender.corpID == "" || sender.secret == "" || sender.agentID == "" || len(sender.corpID) > 1024 || len(sender.secret) > 4096 || len(sender.agentID) > 256 {
		return nil, errors.New("invalid WeChat channel configuration")
	}
	proxy := strings.TrimSpace(text(config["default_proxy"]))
	if enabled, ok := config["default_proxy"].(bool); ok && !enabled {
		proxy = ""
	}
	if proxy != "" {
		if len(proxy) > 2048 || !validHTTPURL(proxy) || strings.ContainsAny(proxy, "?#") {
			return nil, errors.New("invalid WeChat proxy")
		}
		sender.base = strings.TrimRight(proxy, "/")
	}
	return sender, nil
}

func (sender *wechatSender) accessToken(ctx context.Context) (string, error) {
	if sender.token != "" && time.Now().Before(sender.expires) {
		return sender.token, nil
	}
	sender.token = ""
	endpoint := sender.base + "/cgi-bin/gettoken?" + url.Values{"corpid": {sender.corpID}, "corpsecret": {sender.secret}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", errors.New("invalid WeChat token request")
	}
	resp, err := sender.client.Do(req)
	if err != nil {
		return "", errors.New("WeChat token unavailable")
	}
	defer resp.Body.Close()
	var result struct {
		Code  *int        `json:"errcode"`
		Token string      `json:"access_token"`
		TTL   json.Number `json:"expires_in"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result) != nil || result.Code == nil || *result.Code != 0 || result.Token == "" || len(result.Token) > 4096 {
		return "", errors.New("WeChat token unavailable")
	}
	if ttl, err := result.TTL.Int64(); err == nil && ttl > 0 && ttl <= int64((1<<63-1)/time.Second) {
		sender.token = result.Token
		sender.expires = time.Now().Add(time.Duration(ttl) * time.Second)
	}
	return result.Token, nil
}

func (sender *wechatSender) post(ctx context.Context, token string, payload map[string]any) (bool, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return false, err
	}
	address := sender.base + "/cgi-bin/message/send?" + url.Values{"access_token": {token}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return false, errors.New("invalid WeChat message request")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := sender.client.Do(req)
	if err != nil {
		return false, errors.New("WeChat delivery failed")
	}
	defer resp.Body.Close()
	var result struct {
		Code *int `json:"errcode"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result) != nil || result.Code == nil {
		return false, nil
	}
	if *result.Code == 42001 || *result.Code == 40014 {
		sender.token = ""
	}
	return *result.Code == 0, nil
}

func (service notificationService) sendNativeWeChat(ctx context.Context, config map[string]any, title, message, image, clickURL string) (bool, error) {
	return service.sendNativeWeChatTo(ctx, config, title, message, image, clickURL, "@all")
}

func (service notificationService) sendNativeWeChatTo(ctx context.Context, config map[string]any, title, message, image, clickURL, recipient string) (bool, error) {
	sender, err := service.wechatSender(config)
	if err != nil {
		return false, err
	}
	return sender.single(ctx, title, message, image, clickURL, recipient)
}

func (sender *wechatSender) single(ctx context.Context, title, message, image, clickURL, recipient string) (bool, error) {
	token, err := sender.accessToken(ctx)
	if err != nil {
		return false, err
	}
	for index, chunk := range splitNotificationText(message, 2048) {
		chunkTitle := title
		if index > 0 {
			chunkTitle = ""
		}
		var payload map[string]any
		if image != "" {
			payload = map[string]any{
				"touser": recipient, "msgtype": "news", "agentid": sender.agentID,
				"news": map[string]any{"articles": []any{map[string]any{
					"title": chunkTitle, "description": strings.ReplaceAll(chunk, "\n\n", "\n"), "picurl": image, "url": clickURL,
				}}},
			}
		} else {
			content := chunkTitle
			if chunk != "" {
				if content != "" {
					content += "\n"
				}
				content += strings.ReplaceAll(chunk, "\n\n", "\n")
			}
			if clickURL != "" {
				content += "\n\n<a href='" + clickURL + "'>查看详情</a>"
			}
			payload = map[string]any{
				"touser": recipient, "msgtype": "text", "agentid": sender.agentID,
				"text": map[string]any{"content": content}, "safe": 0,
				"enable_id_trans": 0, "enable_duplicate_check": 0,
			}
		}
		ok, err := sender.post(ctx, token, payload)
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

type wechatMessage struct {
	Kind, Title, Text, Image, URL string
	User                          string `json:"user_id"`
	Medias                        []struct{ Title, Type, Vote, URL, Image string }
}

func (sender *wechatSender) send(ctx context.Context, message wechatMessage) (bool, error) {
	recipient := message.User
	if recipient == "" {
		recipient = "@all"
	}
	switch message.Kind {
	case "single":
		if message.Title == "" && message.Text == "" {
			return false, errors.New("empty WeChat message")
		}
		return sender.single(ctx, message.Title, message.Text, message.Image, message.URL, recipient)
	case "list":
		if len(message.Medias) == 0 {
			return false, errors.New("empty WeChat media list")
		}
		articles := make([]map[string]string, 0, len(message.Medias))
		for i, m := range message.Medias {
			title := fmt.Sprintf("%d. %s\n%s", i+1, m.Title, m.Type)
			if m.Vote != "" {
				title += "，" + m.Vote
			}
			articles = append(articles, map[string]string{"title": title, "description": "", "picurl": m.Image, "url": m.URL})
		}
		token, err := sender.accessToken(ctx)
		if err != nil {
			return false, err
		}
		return sender.post(ctx, token, map[string]any{"touser": recipient, "agentid": sender.agentID, "msgtype": "news", "news": map[string]any{"articles": articles}})
	}
	return false, errors.New("unknown WeChat message type")
}

// The first line configures the channel. Each subsequent line receives one boolean
// acknowledgement. The helper keeps credentials and the expiring token in memory.
func SendWeChatMessages(ctx context.Context, in io.Reader, out io.Writer) error {
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 4096), 8<<20)
	if !lines.Scan() {
		return errors.New("missing WeChat channel")
	}
	var config map[string]any
	decoder := json.NewDecoder(bytes.NewReader(lines.Bytes()))
	decoder.UseNumber()
	if decoder.Decode(&config) != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("invalid WeChat channel")
	}
	service := notificationService{client: http.DefaultClient}
	sender, err := service.wechatSender(config)
	if err != nil {
		return err
	}
	for lines.Scan() {
		var message wechatMessage
		ok := false
		if json.Unmarshal(lines.Bytes(), &message) == nil {
			ok, _ = sender.send(ctx, message)
		}
		if _, err := io.WriteString(out, strconv.FormatBool(ok)+"\n"); err != nil {
			return err
		}
	}
	return lines.Err()
}
