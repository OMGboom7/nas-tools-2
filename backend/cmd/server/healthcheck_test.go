package main

import (
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func TestHealthcheckAuthenticatesConfiguredTLSListener(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/health" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"status":"ok","service":"nas-tools-go"}`)
	}))
	defer server.Close()
	dir := t.TempDir()
	cert := filepath.Join(dir, "cert.pem")
	cfg := config.Config{Address: server.Listener.Addr().String(), DisableLegacy: true, ApplicationConfigPath: filepath.Join(dir, "config.yaml")}
	if err := os.WriteFile(cfg.ApplicationConfigPath, []byte(fmt.Sprintf("app: {ssl_cert: %q}", cert)), 0600); err != nil {
		t.Fatal(err)
	}
	raw := append([]byte(nil), server.Certificate().Raw...)
	for _, match := range []bool{true, false} {
		if !match {
			raw[len(raw)-1] ^= 1
		}
		if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}), 0600); err != nil {
			t.Fatal(err)
		}
		if err := healthcheck(t.Context(), cfg); (err == nil) != match {
			t.Fatal(match, err)
		}
	}
}
