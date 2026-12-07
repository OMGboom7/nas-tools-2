package httpserver

import "testing"

func TestPluginConfigMergePreservesPrivateValuesAndChecksEdits(t *testing.T) {
	current := map[string]any{"server": "https://secret.example", "password": "password-secret", "internal_cache": map[string]any{"token": "cache-secret"}, "notes": "old"}
	fields := []pluginConfigField{
		{Key: "server", Type: "text", Required: true, WriteOnly: true}, {Key: "password", Type: "text", WriteOnly: true}, {Key: "key", Type: "text", WriteOnly: true},
		{Key: "notify", Type: "switch"}, {Key: "mode", Type: "select", Options: []pluginConfigChoice{{Value: "white"}}},
		{Key: "sites", Type: "multiselect", Options: []pluginConfigChoice{{Value: "two"}}}, {Key: "notes", Type: "textarea", WriteOnly: true}, {Key: "err_hosts", Type: "textarea", ReadOnly: true},
	}
	merged, message := mergePluginConfig(current, fields, pluginConfigRequest{Values: map[string]any{"key": "replacement", "notify": false, "mode": "white", "sites": []any{"two"}}, ClearConfig: []string{"notes"}})
	if message != "" || merged["server"] != "https://secret.example" || merged["key"] != "replacement" || merged["password"] != "password-secret" || merged["notify"] != false || merged["mode"] != "white" || objectValue(merged["internal_cache"])["token"] != "cache-secret" {
		t.Fatal("invalid merge", message)
	}
	if _, found := merged["notes"]; found {
		t.Fatal("cleared field retained")
	}
	if sites, ok := merged["sites"].([]string); !ok || len(sites) != 1 || sites[0] != "two" {
		t.Fatal("invalid sites")
	}
	for _, input := range []pluginConfigRequest{{Values: map[string]any{"forged": "value"}}, {Values: map[string]any{"mode": "forged"}}, {Values: map[string]any{"err_hosts": "changed"}}, {ClearConfig: []string{"server"}}} {
		if _, message := mergePluginConfig(current, fields, input); message == "" {
			t.Fatal("accepted invalid edit")
		}
	}
}
