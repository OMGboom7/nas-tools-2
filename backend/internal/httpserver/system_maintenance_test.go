package httpserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func TestSystemMaintenanceRESTAndWebCommands(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("app:\n  login_user: admin\n  login_password: password\nsecurity:\n  api_key: fixture-key\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var calls []bool
	var runner *rssRunAPI
	h, err := buildRuntimeRoutes(config.Config{DisableLegacy: true, ApplicationConfigPath: path}, http.DefaultTransport, &runner, func(update bool) error {
		calls = append(calls, update)
		if update {
			return errors.New("fixture update message")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	token := loginForTest(t, h, "admin", "password")
	post := func(method, path, body, contentType, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("Authorization", token)
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		return resp
	}
	add := post("POST", "/api/v1/user/manage", "oper=add&name=viewer&password=strong-password&pris=", "application/x-www-form-urlencoded", token)
	if add.Code != 200 {
		t.Fatal(add.Body.String())
	}
	viewer := loginForTest(t, h, "viewer", "strong-password")
	for _, op := range []struct {
		path, body  string
		update, web bool
	}{
		{"/api/v1/system/restart", "", false, false}, {"/api/v1/system/update", "", true, false},
		{"/do", `{"cmd":"restart"}`, false, true}, {"/do", `{"cmd":"update_system"}`, true, true},
	} {
		n := len(calls)
		for key, code := range map[string]int{"": 401, viewer: 403, "fixture-key": 401} {
			r := post("POST", op.path, op.body, "application/json", key)
			if r.Code != code {
				t.Fatalf("%s %d %s", op.path, r.Code, r.Body.String())
			}
		}
		for _, method := range []string{"GET", "HEAD"} {
			post(method, op.path, op.body, "application/json", token)
		}
		if len(calls) != n {
			t.Fatal("unauthorized operation")
		}
		response := post("POST", op.path, op.body, "application/json", token)
		var b map[string]any
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &b) != nil || len(calls) != n+1 || calls[n] != op.update {
			t.Fatal(response.Code, response.Body.String(), calls)
		}
		if op.update != (b["code"] == float64(1)) || !op.web && b["success"] == op.update {
			t.Fatal(b)
		}
		if op.web && op.update && b["msg"] != "fixture update message" || !op.web && op.update && b["message"] != "fixture update message" {
			t.Fatal(b)
		}
	}
}
