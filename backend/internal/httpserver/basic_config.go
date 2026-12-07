package httpserver

import (
	"net/http"
	"os"
	"strings"
)

type basicConfigField struct {
	Key     string      `json:"key"`
	Label   string      `json:"label"`
	Group   string      `json:"group"`
	Kind    string      `json:"kind"`
	Options [][2]string `json:"options,omitempty"`
}

type basicConfigValue struct {
	basicConfigField
	Value      any  `json:"value,omitempty"`
	Configured bool `json:"configured,omitempty"`
}

func (api configurationAPI) basic(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !api.requireAdministrator(w, r) {
		return
	}
	snapshot, err := api.store.Snapshot()
	if err != nil {
		writeAPIError(w, 500, 1, "配置读取失败")
		return
	}
	fields := make([]basicConfigValue, 0, len(basicConfigDefinitions))
	for _, field := range basicConfigDefinitions {
		var value any = snapshot
		for _, part := range strings.Split(field.Key, ".") {
			value = objectValue(value)[part]
		}
		if field.Key == "media.default_rmt_mode" && os.Getenv("NASTOOL_VERSION") == "lite" {
			if _, err := os.Stat("/.dockerenv"); err == nil {
				field.Options = field.Options[:4]
			}
		}
		entry := basicConfigValue{basicConfigField: field}
		switch field.Kind {
		case "secret":
			if schemes, ok := value.(map[string]any); ok && field.Key == "app.proxies" {
				for _, v := range schemes {
					entry.Configured = entry.Configured || text(v) != ""
				}
			} else {
				entry.Configured = text(value) != ""
			}
		case "checkbox":
			entry.Value = truthy(value)
		default:
			switch v := value.(type) {
			case []any:
				parts := make([]string, 0, len(v))
				for _, p := range v {
					if item, ok := p.(string); ok {
						parts = append(parts, item)
					}
				}
				entry.Value = strings.Join(parts, ",")
			case map[string]any:
				// Unexpected objects may contain credentials belonging to other settings.
				entry.Value = ""
			default:
				entry.Value = text(value)
			}
			if entry.Value == "" && len(field.Options) > 0 {
				entry.Value = field.Options[0][0]
			}
		}
		fields = append(fields, entry)
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": fields})
}
