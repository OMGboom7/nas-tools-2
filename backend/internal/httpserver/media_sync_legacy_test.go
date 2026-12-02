package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/mediasync"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

func awaitManualReceipt(t *testing.T, h http.Handler, token, previous string) mediasync.Activity {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		w := nativeJSONRequest(h, "GET", "/api/v1/library/sync/progress", token, "")
		var envelope struct {
			Data struct{ Activities []mediasync.Activity }
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &envelope) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		if a := envelope.Data.Activities; len(a) > 0 && a[0].ID != previous && a[0].State != "collecting" {
			return a[0]
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("collector did not finish")
	return mediasync.Activity{}
}

func TestMediaSyncLegacyCommandAsyncAndSavedSelection(t *testing.T) {
	f := newMediaSyncFixture(t)
	store, err := systemconfig.Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const route = "/api/v1/library/sync/start"
	for _, spec := range []struct {
		token, body string
		want        int
	}{
		{"", `{"librarys":["films"]}`, 401}, {f.token, `{"librarys":42}`, 400}, {f.token, `{}`, 400},
	} {
		if w := nativeJSONRequest(f.handler, "POST", route, spec.token, spec.body); w.Code != spec.want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	entered, release := make(chan struct{}), make(chan struct{})
	f.afterRead = func() { close(entered); <-release }
	w := nativeJSONRequest(f.handler, "POST", "/do", f.token, `{"cmd":"start_mediasync","data":{"librarys":["films"]}}`)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"code":0}` {
		t.Fatal(w.Code, w.Body.String())
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("collector not running")
	}
	w = performFormRequest(f.handler, route, f.token, url.Values{"librarys": {"[]"}})
	close(release)
	if w.Code != 409 {
		t.Fatal("concurrent operation accepted", w.Code)
	}
	a := awaitManualReceipt(t, f.handler, f.token, "")
	if a.State != "completed" || a.Progress.ItemsDone != 1 || a.SnapshotGeneration == "" {
		t.Fatal(a)
	}
	if raw, err := store.Get(context.Background(), "SyncLibrary"); err != nil || raw != `["films"]` {
		t.Fatal(raw, err)
	}
	stream := nativeJSONRequest(f.handler, "GET", "/stream-progress?type=mediasync", f.token, "")
	if stream.Code != 200 || !strings.Contains(stream.Body.String(), a.SnapshotGeneration) || !strings.Contains(stream.Body.String(), `"value":100`) {
		t.Fatal(stream.Code, stream.Body.String())
	}
	f.afterRead = nil
	f.mode = "missing"
	w = performFormRequest(f.handler, route, f.token, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Body.String())
	}
	b := awaitManualReceipt(t, f.handler, f.token, a.ID)
	if b.State != "failed" {
		t.Fatal(b)
	}
	if s, _ := f.view(t); s.Generation != a.SnapshotGeneration {
		t.Fatal(s)
	}
	w = performFormRequest(f.handler, route, f.token, url.Values{"librarys": {"[]"}})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	c := awaitManualReceipt(t, f.handler, f.token, b.ID)
	if c.State != "completed" || len(c.Libraries) != 0 || c.SnapshotGeneration == a.SnapshotGeneration {
		t.Fatal(c)
	}
	if s, _ := f.view(t); s.Total != 0 || s.Generation != c.SnapshotGeneration {
		t.Fatal(s)
	}
}

func TestMediaSyncLegacyCLIAndMixedHTTPShareSnapshot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/emby/Users":
			w.Write([]byte(`[{"Id":"u","Name":"viewer","Policy":{"IsAdministrator":true}}]`))
		case "/emby/Users/u/Views":
			w.Write([]byte(`{"Items":[{"Id":"films","Name":"Movies","CollectionType":"movies"}],"TotalRecordCount":1}`))
		case "/emby/Users/u/Items":
			w.Write([]byte(`{"Items":[{"Id":"m","Name":"Test","Type":"Movie"}],"TotalRecordCount":1}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	h, token, dbPath := nativeServicesFixture(t, "media:\n  media_server: emby\nemby:\n  host: "+srv.URL+"\n  username: viewer\n  api_key: dummy\n", nil, http.DefaultTransport)
	path := filepath.Join(filepath.Dir(dbPath), "config.yaml")
	var out bytes.Buffer
	if err := MediaSyncCommand(context.Background(), path, strings.NewReader(`{"librarys":["films"]}`), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"stage":"publishing"`) || !strings.Contains(out.String(), `"total":1`) {
		t.Fatal(out.String())
	}
	first := awaitManualReceipt(t, h, token, "")
	if first.Actor != "legacy" || first.State != "completed" {
		t.Fatal(first)
	}
	w := performFormRequest(h, "/api/v1/library/sync/start", token, nil)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	second := awaitManualReceipt(t, h, token, first.ID)
	if second.Actor != "admin" || second.State != "completed" || second.Progress.ItemsDone != 1 {
		t.Fatal(second)
	}
	restored, err := newHandler(config.Config{DisableLegacy: true, ApplicationConfigPath: path}, http.DefaultTransport)
	if err != nil {
		t.Fatal(err)
	}
	status := nativeJSONRequest(restored, "POST", "/api/v1/library/sync/status", token, `{}`)
	if status.Code != 200 || !strings.Contains(status.Body.String(), second.SnapshotGeneration) {
		t.Fatal(status.Code, status.Body.String())
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dbPath), "media.db")); err != nil {
		t.Fatal(err)
	}
}
