package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestSynologyCommandDirectAndBroadcast(t *testing.T) {
	var mu sync.Mutex
	var users []int64
	var captions []string
	lists := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodGet {
			lists++
			if r.URL.Path != "/webapi/entry.cgi" || r.URL.Query().Get("token") != "fixture" {
				t.Error("wrong user list")
			}
			_, _ = w.Write([]byte(`{"data":{"users":[{"user_id":2},{"user_id":"2"},{"user_id":"3"}]}}`))
			return
		}
		var payload struct {
			Text  string
			Users []int64 `json:"user_ids"`
		}
		if r.URL.Path != "/bot" || r.ParseForm() != nil || json.Unmarshal([]byte(r.PostForm.Get("payload")), &payload) != nil || len(payload.Users) != 1 {
			t.Error("invalid message payload")
			w.WriteHeader(400)
			return
		}
		users = append(users, payload.Users[0])
		captions = append(captions, payload.Text)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer server.Close()
	cfg := map[string]string{"webhook_url": server.URL + "/bot", "token": "fixture"}
	send := func(kind string, variables map[string]any) error {
		b, err := json.Marshal(map[string]any{"config": cfg, "variables": variables})
		if err != nil {
			t.Fatal(err)
		}
		return SendSynologyCommand(context.Background(), kind, strings.NewReader(string(b)))
	}
	if err := send("single", map[string]any{"user_id": "9007199254740993", "title": "测试\n进度", "text": "100%\n\nA+B", "image": "image", "url": "https://fixture.invalid/?a=1&b=2"}); err != nil {
		t.Fatal(err)
	}
	if err := send("list", map[string]any{"title": "选择", "medias": []map[string]string{{"title": "甲", "type": "电影", "url": "one", "vote": "8"}, {"title": "乙", "type": "剧集", "url": "two"}}}); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"0", "invalid", "-2"} {
		if err := send("single", map[string]any{"user_id": user, "title": "测试"}); err == nil {
			t.Error("accepted invalid direct recipient")
		}
	}
	if err := send("list", map[string]any{"title": "选择", "medias": []string{}}); err == nil {
		t.Error("accepted empty list")
	}
	mu.Lock()
	defer mu.Unlock()
	list := "*选择*\n1. <one|甲>\n电影，8\n2. <two|乙>\n剧集"
	want := []string{"*测试*\n进度\n100%\nA+B\n\n<https://fixture.invalid/?a=1&b=2|查看详情>", list, list}
	if lists != 1 || !reflect.DeepEqual(users, []int64{9007199254740993, 2, 3}) || !reflect.DeepEqual(captions, want) {
		t.Fatalf("lookups=%d recipients=%v captions=%q", lists, users, captions)
	}
}

func TestSynologyReplyRequiresReceipt(t *testing.T) {
	for _, tc := range []struct {
		ack string
		ok  bool
	}{
		{`{"success":true}`, true}, {`{"error":{"code":0}}`, true}, {`{"success":false}`, false},
		{`{"success":true,"error":{"code":41}}`, false}, {`{"error":{"code":"garbled"}}`, false}, {`{}`, false}, {"not JSON", false},
	} {
		service := notificationService{client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodPost || r.URL.Path != "/bot" {
				t.Fatal("reply looked up other recipients")
			}
			return jsonResponse(r, tc.ack), nil
		})}}
		got, err := service.sendNativeReply(context.Background(), "synologychat", map[string]any{"webhook_url": "https://fixture.invalid/bot"}, "7", "标题", "回复")
		if err != nil || got != tc.ok {
			t.Errorf("ack %s: sent=%t err=%v", tc.ack, got, err)
		}
	}
}
