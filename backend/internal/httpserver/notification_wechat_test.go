package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWeChatSessionReusesAndInvalidatesToken(t *testing.T) {
	var tokens, sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/relay/cgi-bin/gettoken":
			n := tokens.Add(1)
			if r.URL.Query().Get("corpsecret") != "secret+&" {
				t.Error("incorrect secret encoding")
			}
			fmt.Fprintf(w, `{"errcode":0,"access_token":"token%d","expires_in":7200}`, n)
		case "/relay/cgi-bin/message/send":
			n := sends.Add(1)
			if r.URL.Query().Get("access_token") != fmt.Sprintf("token%d", tokens.Load()) {
				t.Error("incorrect token")
			}
			var body struct {
				ToUser, AgentID, MsgType string
				News                     struct {
					Articles []struct{ Title, PicURL, URL string }
				}
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.AgentID != "9007199254740993" {
				t.Error("lost saved application ID")
			}
			if n == 2 {
				a := body.News.Articles
				if body.ToUser != "alice" || body.MsgType != "news" || len(a) != 2 || a[0].Title != "1. 甲\n电影，8.2" || a[0].PicURL != "cover" || a[1].Title != "2. 乙\n剧集" || a[1].PicURL != "poster" || a[1].URL != "tv" {
					t.Errorf("unexpected list: %+v", body)
				}
			} else if body.ToUser != "@all" {
				t.Error("unexpected recipient")
			}
			if n == 3 {
				fmt.Fprint(w, `{"errcode":42001}`)
				return
			}
			fmt.Fprint(w, `{"errcode":0}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	config := fmt.Sprintf(`{"corpid":"corp","corpsecret":"secret+&","agentid":9007199254740993,"default_proxy":%q}`, server.URL+"/relay")
	single := `{"kind":"single","title":"新到"}`
	rows := []string{config, single, `{"kind":"list","user_id":"alice","medias":[{"title":"甲","type":"电影","vote":"8.2","image":"cover"},{"title":"乙","type":"剧集","image":"poster","url":"tv"}]}`, single, single, "{", `{"kind":"list","medias":[]}`}
	var out bytes.Buffer
	if err := SendWeChatMessages(context.Background(), strings.NewReader(strings.Join(rows, "\n")), &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "true\ntrue\nfalse\ntrue\nfalse\nfalse\n" || tokens.Load() != 2 || sends.Load() != 4 {
		t.Fatalf("receipts=%q tokens=%d sends=%d", out.String(), tokens.Load(), sends.Load())
	}
}

func TestWeChatBooleanProxyAndTokenExpiry(t *testing.T) {
	var tokens int
	service := notificationService{client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "qyapi.weixin.qq.com" || r.URL.Path != "/cgi-bin/gettoken" {
			t.Fatal("unexpected token destination")
		}
		tokens++
		return jsonResponse(r, `{"errcode":0,"access_token":"fixture","expires_in":7200}`), nil
	})}}
	cfg := map[string]any{"corpid": "c", "corpsecret": "s", "agentid": "7", "default_proxy": false}
	sender, err := service.wechatSender(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if i == 2 {
			sender.expires = sender.expires.AddDate(-1, 0, 0)
		}
		if _, err := sender.accessToken(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if tokens != 2 {
		t.Fatalf("token fetches=%d", tokens)
	}
	cfg["default_proxy"] = true
	if _, err := service.wechatSender(cfg); err == nil {
		t.Fatal("accepted a proxy without an address")
	}
}
