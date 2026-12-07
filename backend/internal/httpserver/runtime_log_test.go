package httpserver

import (
	"bufio"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/runlog"
)

func TestRuntimeLogConcurrentStreamsAndLogout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("app: {login_user: fixture, login_password: fixture-pass}\nsecurity: {api_key: log-fixture}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	buffer := runlog.New()
	handler, err := newHandler(config.Config{ApplicationConfigPath: path, RunLog: buffer}, nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	defer buffer.Close()
	client := &http.Client{Timeout: 8 * time.Second}
	request := func(method, path, token string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", token)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	for _, path := range []string{"/stream-logging", "/api/v1/system/logs"} {
		res := request("GET", path, "")
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatalf("%s status %d", path, res.StatusCode)
		}
	}
	first := loginForTest(t, handler, "fixture", "fixture-pass")
	second := loginForTest(t, handler, "fixture", "fixture-pass")
	logger := slog.New(buffer.Capture(slog.NewTextHandler(io.Discard, nil)))
	logger.Info("【A】<first>", "token", "private-value")
	stream := func(token, source string) *bufio.Scanner {
		t.Helper()
		res := request("GET", "/stream-logging?source="+source, token)
		t.Cleanup(func() { res.Body.Close() })
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatalf("stream: %s", res.Status)
		}
		return bufio.NewScanner(res.Body)
	}
	read := func(scanner *bufio.Scanner) []runlog.Entry {
		t.Helper()
		if !scanner.Scan() || !strings.HasPrefix(scanner.Text(), "data: ") {
			t.Fatalf("missing data: %v", scanner.Err())
		}
		var rows []runlog.Entry
		if err := json.Unmarshal([]byte(strings.TrimPrefix(scanner.Text(), "data: ")), &rows); err != nil {
			t.Fatal(err)
		}
		if !scanner.Scan() || scanner.Text() != "" {
			t.Fatal("missing event separator")
		}
		return rows
	}
	a, b := stream(first, "A"), stream(second, "B")
	if rows := read(a); len(rows) != 1 || rows[0].Text != "&lt;first&gt;" {
		t.Fatalf("initial A: %+v", rows)
	}
	if rows := read(b); len(rows) != 0 {
		t.Fatalf("initial B: %+v", rows)
	}
	logger.Info("【A】second")
	logger.Info("【B】third")
	if rows := read(a); len(rows) != 1 || rows[0].Text != "second" {
		t.Fatalf("live A: %+v", rows)
	}
	if rows := read(b); len(rows) != 1 || rows[0].Text != "third" {
		t.Fatalf("live B: %+v", rows)
	}
	snapshot := request("GET", "/api/v1/system/logs?source=A", first)
	var decoded struct{ Data []runlog.Entry }
	err = json.NewDecoder(snapshot.Body).Decode(&decoded)
	snapshot.Body.Close()
	if err != nil || len(decoded.Data) != 2 || decoded.Data[0].Text != "<first>" {
		t.Fatalf("snapshot: %+v %v", decoded, err)
	}
	out := request("POST", "/api/v1/system/logout", first)
	out.Body.Close()
	if out.StatusCode != 200 {
		t.Fatal(out.Status)
	}
	if a.Scan() || a.Err() != nil {
		t.Fatalf("revoked session remained open: %s %v", a.Text(), a.Err())
	}
	logger.Info("【B】fourth")
	for {
		rows := read(b)
		if len(rows) == 1 && rows[0].Text == "fourth" {
			break
		}
	}
}
