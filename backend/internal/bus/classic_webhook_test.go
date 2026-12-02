package bus

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestClassicWebhookDelivery(t *testing.T) {
	db, store := hookFixture(t)
	var hits atomic.Int32
	var status atomic.Int32
	status.Store(204)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if len(r.Header.Get("X-NASTool-Event-ID")) != 32 || r.URL.Query().Get("existing") != "1" {
			t.Error("missing original query or occurrence")
		}
		switch r.Method {
		case "POST":
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != `{"type":"transfer.finished","data":{"z":"private-path","a":9007199254740999}}` {
				t.Errorf("wrong POST body %s", body)
			}
		case "GET":
			if !reflect.DeepEqual(r.URL.Query()["data"], []string{"z", "a"}) || r.URL.Query().Get("type") != "subtitle.download" {
				t.Errorf("wrong GET %s", r.URL.RawQuery)
			}
		default:
			t.Error(r.Method)
		}
		if status.Load() == 302 {
			w.Header().Set("Location", "/unexpected")
		}
		w.WriteHeader(int(status.Load()))
	}))
	defer server.Close()
	q := ClassicWebhook{ID: strings.Repeat("1", 32), URL: server.URL + "?existing=1", Method: "post", EventWebhookEnvelope: EventWebhookEnvelope{"transfer.finished", json.RawMessage(`{"z":"private-path","a":9007199254740999}`)}}
	check := func(want string) {
		t.Helper()
		state, err := q.Deliver(t.Context(), db, nil)
		if err != nil || state != want {
			t.Fatalf("state %q, err %v, want %q", state, err, want)
		}
	}
	save := func() {
		hookSetting(t, db, EventWebhookKey, map[string]string{"webhook_url": q.URL, "method": q.Method, "get_encoding": "json"})
	}
	save()
	check("inactive")
	hookSetting(t, db, "UserInstalledPlugins", []string{"Other", "Webhook"})
	q.Method = "get"
	check("inactive")
	q.Method = "post"
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			state, err := q.Deliver(t.Context(), db, nil)
			if err != nil || state != "sent" && state != "intent" {
				t.Errorf("concurrent state %q, %v", state, err)
			}
		}()
	}
	wg.Wait()
	check("sent")
	if hits.Load() != 1 {
		t.Fatal("duplicate POST", hits.Load())
	}
	if _, _, active, err := store.EventWebhookScope(t.Context()); err != nil || active {
		t.Fatal("classic callback opened native scope", err)
	}
	q.Type = "download.fail"
	if _, err := q.Deliver(t.Context(), db, nil); !errors.Is(err, ErrEventWebhook) {
		t.Fatal("conflicting replay", err)
	}
	q.ID = strings.Repeat("2", 32)
	q.Type = "subtitle.download"
	q.Method = "get"
	save()
	status.Store(302)
	check("uncertain")
	check("uncertain")
	if hits.Load() != 2 {
		t.Fatal("redirect followed or repeated", hits.Load())
	}
	var digest, state string
	var code int
	if err := db.QueryRow("SELECT DIGEST,STATE,STATUS FROM GO_CLASSIC_WEBHOOK_RECEIPTS WHERE ID=?", q.ID).Scan(&digest, &state, &code); err != nil || len(digest) != 64 || state != "uncertain" || code != 302 {
		t.Fatal("receipt", state, code, err)
	}
}
