package config

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
)

// WebListener is resolved after first-start initialization creates config.yaml.
type WebListener struct {
	Address  string
	CertFile string
	KeyFile  string
}

type webSettings struct {
	host  string
	port  int
	cert  string
	key   string
	debug bool
}

func webPort(value any) (int, bool) {
	raw := fmt.Sprint(value)
	if raw == "" || strings.Trim(raw, "0123456789") != "" {
		return 0, false
	}
	port, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return port, true
}

func loadWebSettings(path string, forceIPv4 bool) (webSettings, error) {
	cfg, err := NewStore(path).Snapshot()
	if err != nil {
		return webSettings{}, err
	}
	app, _ := cfg["app"].(map[string]any)
	s := webSettings{host: "::", port: 3000}
	if forceIPv4 && len(app) != 0 {
		s.host = "0.0.0.0"
	} else if value := app["web_host"]; value != nil && value != "" {
		host, ok := value.(string)
		if !ok {
			return s, fmt.Errorf("app.web_host must be a host name or IP address")
		}
		s.host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	if p, ok := webPort(app["web_port"]); ok {
		s.port = p
	}
	for name, field := range map[string]*string{"ssl_cert": &s.cert, "ssl_key": &s.key} {
		if v := app[name]; v != nil {
			p, ok := v.(string)
			if !ok {
				return s, fmt.Errorf("app.%s must be a file path", name)
			}
			*field = p
		}
	}
	switch v := app["debug"].(type) {
	case bool:
		s.debug = v
	case string:
		s.debug = v != ""
	case int:
		s.debug = v != 0
	}
	return s, nil
}

func (c Config) Listener() (WebListener, error) {
	if !c.DisableLegacy {
		addr := c.Address
		if addr == "" {
			addr = ":3001"
		}
		return WebListener{Address: addr}, nil
	}
	s, err := loadWebSettings(c.ApplicationConfigPath, false)
	if err != nil {
		return WebListener{}, err
	}
	addr := c.Address
	if addr == "" {
		addr = net.JoinHostPort(s.host, strconv.Itoa(s.port))
	}
	if s.key != "" && s.cert == "" {
		return WebListener{}, fmt.Errorf("app.ssl_key requires app.ssl_cert")
	}
	// A certificate PEM can also contain its private key.
	if s.cert != "" && s.key == "" {
		s.key = s.cert
	}
	return WebListener{Address: addr, CertFile: s.cert, KeyFile: s.key}, nil
}

// LegacyWebArgs supplies the transitional Flask entry point, including its
// private loopback listener behind the React service.
func LegacyWebArgs(path string, ipv4 bool, out io.Writer) error {
	s, err := loadWebSettings(path, ipv4)
	if err != nil {
		return err
	}
	if port, ok := webPort(os.Getenv("NASTOOL_LEGACY_PORT")); ok && os.Getenv("NASTOOL_UI_MODE") == "react" {
		s = webSettings{host: "127.0.0.1", port: port}
	}
	args := map[string]any{"host": s.host, "port": s.port, "debug": s.debug, "threaded": true, "use_reloader": false}
	if s.cert != "" {
		var key any
		if s.key != "" {
			key = s.key
		}
		args["ssl_context"] = []any{s.cert, key}
	}
	return json.NewEncoder(out).Encode(args)
}
