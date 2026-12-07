package httpserver

import (
	"net/http"
	"strings"
)

type pluginConfigChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type pluginConfigField struct {
	Key         string               `json:"key"`
	Title       string               `json:"title"`
	Section     string               `json:"section"`
	Type        string               `json:"type"`
	Required    bool                 `json:"required"`
	Tooltip     string               `json:"tooltip"`
	Placeholder string               `json:"placeholder"`
	Options     []pluginConfigChoice `json:"options"`
	Default     any                  `json:"default"`
	WriteOnly   bool                 `json:"writeOnly"`
	Configured  bool                 `json:"configured"`
	ReadOnly    bool                 `json:"readOnly"`
}

type pluginConfigDetail struct {
	Stored *storedPluginSettings  `json:"stored,omitempty"`
	ID     string                 `json:"id"`
	Name   string                 `json:"name"`
	Fields []pluginConfigField    `json:"fields"`
	Values map[string]any         `json:"values"`
	Meta   pluginConfigDetailMeta `json:"meta"`
}

type pluginConfigDetailMeta struct {
	HasPage     bool   `json:"hasPage"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

type pluginConfigRequest struct {
	Fingerprint string         `json:"fingerprint,omitempty"`
	Values      map[string]any `json:"values"`
	ClearConfig []string       `json:"clearConfig"`
}

func (service pluginService) serveConfig(response http.ResponseWriter, request *http.Request) {
	if service.dispatchPlugin(response, request, strings.TrimSpace(request.PathValue("id")), "get") {
		return
	}
	if service.serveStoredPluginConfig(response, request, strings.TrimSpace(request.PathValue("id"))) {
		return
	}
	service.unavailablePlugin(response, request, strings.TrimSpace(request.PathValue("id")))
}

func (service pluginService) updateConfig(response http.ResponseWriter, request *http.Request) {
	if service.dispatchPlugin(response, request, strings.TrimSpace(request.PathValue("id")), "save") {
		return
	}
	service.unavailablePlugin(response, request, strings.TrimSpace(request.PathValue("id")))
}

func cleanPluginKey(value any) string {
	key := strings.TrimSpace(text(value))
	if key == "" || len(key) > 120 {
		return ""
	}
	for _, character := range key {
		if (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') &&
			(character < '0' || character > '9') && character != '_' && character != '-' && character != '.' {
			return ""
		}
	}
	return key
}

func pluginChoiceExists(options []pluginConfigChoice, value string) bool {
	for _, option := range options {
		if option.Value == value {
			return true
		}
	}
	return false
}

func configuredPluginValue(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(item) != ""
	case []any:
		return len(item) > 0
	default:
		return true
	}
}

func mergePluginConfig(current map[string]any, fields []pluginConfigField, input pluginConfigRequest) (map[string]any, string) {
	merged := make(map[string]any, len(current)+len(fields))
	for key, value := range current {
		merged[key] = value
	}
	byKey := make(map[string]pluginConfigField, len(fields))
	for _, field := range fields {
		byKey[field.Key] = field
	}
	for key := range input.Values {
		if _, ok := byKey[key]; !ok {
			return nil, "unknown plugin configuration field"
		}
	}
	clear := map[string]bool{}
	for _, key := range input.ClearConfig {
		field, ok := byKey[key]
		if !ok || !field.WriteOnly || field.ReadOnly {
			return nil, "plugin configuration field cannot be cleared"
		}
		clear[key] = true
	}
	for key, raw := range input.Values {
		field := byKey[key]
		if field.ReadOnly {
			return nil, "read-only plugin configuration field cannot be changed"
		}
		switch field.Type {
		case "text", "textarea":
			value, ok := raw.(string)
			if !ok || len([]rune(value)) > 20000 || strings.ContainsRune(value, '\x00') {
				return nil, "plugin text configuration is invalid"
			}
			if value != "" {
				merged[key] = value
			}
		case "switch":
			value, ok := raw.(bool)
			if !ok {
				return nil, "plugin switch configuration is invalid"
			}
			merged[key] = value
		case "select":
			value, ok := raw.(string)
			if !ok || !pluginChoiceExists(field.Options, value) {
				return nil, "plugin select configuration is invalid"
			}
			merged[key] = value
		case "multiselect":
			values, ok := raw.([]any)
			if !ok || len(values) > len(field.Options) {
				return nil, "plugin multi-select configuration is invalid"
			}
			selected := make([]string, 0, len(values))
			seen := map[string]bool{}
			for _, rawValue := range values {
				value, ok := rawValue.(string)
				if !ok || !pluginChoiceExists(field.Options, value) || seen[value] {
					return nil, "plugin multi-select configuration is invalid"
				}
				seen[value] = true
				selected = append(selected, value)
			}
			merged[key] = selected
		}
	}
	for key := range clear {
		delete(merged, key)
	}
	for _, field := range fields {
		if !field.Required || field.ReadOnly || field.Type == "switch" {
			continue
		}
		if !configuredPluginValue(merged[field.Key]) {
			return nil, "required plugin configuration is missing: " + field.Title
		}
	}
	return merged, ""
}
