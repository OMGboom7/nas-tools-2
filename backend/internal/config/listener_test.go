package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestListenerUsesSavedNetworkSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	for _, tc := range []struct {
		yaml, override, addr, cert, key string
		invalid                         bool
	}{
		{"app: {}", "", "[::]:3000", "", "", false},
		{"app: {web_host: '[::1]', web_port: '03443', ssl_cert: cert.pem, ssl_key: key.pem}", "", "[::1]:3443", "cert.pem", "key.pem", false},
		{"app: {web_host: localhost, web_port: auto, ssl_cert: both.pem}", "127.0.0.1:9000", "127.0.0.1:9000", "both.pem", "both.pem", false},
		{"app: {web_host: 127.0.0.1, web_port: auto}", "", "127.0.0.1:3000", "", "", false},
		{"app: {ssl_key: private.pem}", "", "", "", "", true},
		{"app: {web_host: [127.0.0.1]}", "", "", "", "", true},
	} {
		if err := os.WriteFile(path, []byte(tc.yaml), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := (Config{DisableLegacy: true, ApplicationConfigPath: path, Address: tc.override}).Listener()
		if (err != nil) != tc.invalid || got != (WebListener{tc.addr, tc.cert, tc.key}) {
			t.Fatal(tc, got, err)
		}
	}
	mixed, err := (Config{ApplicationConfigPath: path}).Listener()
	if err != nil || mixed != (WebListener{Address: ":3001"}) {
		t.Fatal(mixed, err)
	}
}

func TestLegacyListenerPreservesFlaskArguments(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte("app: {web_host: '[::1]', web_port: '4000', ssl_cert: cert, debug: true}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		ipv4, internal bool
		host           string
		port           int
	}{{false, false, "::1", 4000}, {true, false, "0.0.0.0", 4000}, {true, true, "127.0.0.1", 3002}} {
		t.Setenv("NASTOOL_UI_MODE", "")
		if tc.internal {
			t.Setenv("NASTOOL_UI_MODE", "react")
		}
		t.Setenv("NASTOOL_LEGACY_PORT", "3002")
		var out bytes.Buffer
		if err := LegacyWebArgs(p, tc.ipv4, &out); err != nil {
			t.Fatal(err)
		}
		var data struct {
			Host            string
			Port            int
			Debug, Threaded bool
			Reload          bool  `json:"use_reloader"`
			SSL             []any `json:"ssl_context"`
		}
		if err := json.Unmarshal(out.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		if data.Host != tc.host || data.Port != tc.port || !data.Threaded || data.Reload || data.Debug == tc.internal {
			t.Fatal(data)
		}
		if tc.internal && data.SSL != nil || !tc.internal && (len(data.SSL) != 2 || data.SSL[0] != "cert" || data.SSL[1] != nil) {
			t.Fatal(data.SSL)
		}
	}
}
