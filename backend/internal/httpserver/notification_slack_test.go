package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestSlackCommandMediaNumbersAndReceipts(t *testing.T) {
	posts := 0
	service := notificationService{client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost || r.URL.String() != "https://slack.com/api/chat.postMessage" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatal("unexpected Slack destination")
		}
		var body struct {
			Channel string
			Blocks  []struct {
				Text      struct{ Text string }
				Accessory *struct {
					ImageURL string `json:"image_url"`
				}
				Elements []struct {
					Value  string
					Action string `json:"action_id"`
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		posts++
		count := 24
		if posts == 3 {
			count = 1
		}
		if body.Channel != "U42" || len(body.Blocks) != 2+2*count || body.Blocks[0].Text.Text != "*共找到49条相关信息，请选择*" {
			t.Fatalf("bad list on page %d: %d", posts, len(body.Blocks))
		}
		for i := 0; i < count; i++ {
			n := (posts-1)*24 + i + 1
			section, button := body.Blocks[2+i*2], body.Blocks[3+i*2]
			serial := strconv.Itoa(n)
			if !strings.HasPrefix(section.Text.Text, serial+". *<") || len(button.Elements) != 1 || button.Elements[0].Value != serial || button.Elements[0].Action != "actionId-"+serial {
				t.Fatal("button no longer matches the original selection")
			}
			if (n%2 == 0) != (section.Accessory != nil) {
				t.Fatal("unexpected poster handling")
			}
		}
		if posts == 2 {
			return jsonResponse(r, `{"ok":false}`), nil
		}
		return jsonResponse(r, `{"ok":true}`), nil
	})}}
	items := make([]slackMedia, 49)
	for i := range items {
		items[i] = slackMedia{Title: "影片", URL: "link", Type: "电影", Overview: "简介"}
		if i%2 == 1 {
			items[i].Poster = "poster"
		}
	}
	body, _ := json.Marshal(map[string]any{"config": map[string]string{"bot_token": "fixture"}, "user": "U42", "medias": items})
	if err := service.sendSlackCommand(context.Background(), "list", bytes.NewReader(body)); err == nil || posts != 2 {
		t.Fatalf("failed batch continued or succeeded: posts=%d err=%v", posts, err)
	}
}

func TestSlackMentionTargetsOriginalConversation(t *testing.T) {
	calls := 0
	service := notificationService{client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var body map[string]string
		if r.URL.Path != "/api/chat.postMessage" || json.NewDecoder(r.Body).Decode(&body) != nil || body["channel"] != "C123" || body["text"] != "收到，请稍等... <@U42>" || body["thread_ts"] != "123.45" {
			t.Fatal("wrong mention reply")
		}
		calls++
		return jsonResponse(r, `{"ok":true}`), nil
	})}}
	msg := `{"config":{"bot_token":"fixture"},"user":"U42","channel":"C123","thread":"123.45"}`
	if err := service.sendSlackCommand(context.Background(), "mention", strings.NewReader(msg)); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"list", "single", "other"} {
		if err := service.sendSlackCommand(context.Background(), kind, strings.NewReader(msg)); err == nil {
			t.Fatal("accepted empty or unsupported message")
		}
	}
	if calls != 1 {
		t.Fatal("invalid message sent")
	}
}
