package httpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
)

var errConfigInput = errors.New("配置项无效")

// Keep JSON numbers numeric when translating inputs to YAML, including
// integers larger than JavaScript's safe integer range.
func configValue(value any) (any, error) {
	switch v := value.(type) {
	case json.Number:
		if !strings.ContainsAny(v.String(), ".eE") {
			if n, e := v.Int64(); e == nil {
				return n, nil
			}
			if n, e := strconv.ParseUint(v.String(), 10, 64); e == nil {
				return n, nil
			}
			return nil, errConfigInput
		}
		n, e := v.Float64()
		if e != nil {
			return nil, errConfigInput
		}
		return n, nil
	case map[string]any:
		for k, item := range v {
			updated, e := configValue(item)
			if e != nil {
				return nil, e
			}
			v[k] = updated
		}
	case []any:
		for i, item := range v {
			updated, e := configValue(item)
			if e != nil {
				return nil, e
			}
			v[i] = updated
		}
	}
	return value, nil
}

func applyConfiguration(store *config.Store, path string, items map[string]any) (bool, error) {
	var preview bool
	if v, ok := items["test"]; ok {
		var valid bool
		preview, valid = v.(bool)
		if !valid {
			return false, fmt.Errorf("%w：测试标记必须为布尔值", errConfigInput)
		}
		delete(items, "test")
	}
	if len(items) == 0 {
		return preview, nil
	}
	category, changed := items["media.category"]
	if section, ok := items["media"].(map[string]any); ok {
		category, changed = section["category"]
	}
	if changed && category != nil {
		name, ok := category.(string)
		if !ok {
			return false, errConfigInput
		}
		if name = strings.TrimSpace(name); name != "" {
			if _, err := (mediaCategoryAPI{configPath: path}).policyPath(name); err != nil {
				return false, fmt.Errorf("%w：非法二级分类策略名称", errConfigInput)
			}
		}
	}
	for path, v := range items {
		parts := strings.Split(path, ".")
		for i := 1; i < len(parts); i++ {
			if _, exists := items[strings.Join(parts[:i], ".")]; exists {
				return false, fmt.Errorf("%w：同一请求包含重叠的配置键", errConfigInput)
			}
		}
		value, err := configValue(v)
		if err != nil {
			return false, err
		}
		items[path] = value
	}
	// A section replacement must apply the same credential rules as dotted
	// fields while retaining the caller's whole-section replacement semantics.
	for _, section := range []string{"app", "security"} {
		if obj, ok := items[section].(map[string]any); ok {
			fields := map[string]any{}
			for k, v := range obj {
				fields[section+"."+k] = v
			}
			if err := normalizeSensitiveConfiguration(fields); err != nil {
				return false, fmt.Errorf("%w：%s", errConfigInput, err)
			}
			for k := range obj {
				obj[k] = fields[section+"."+k]
			}
		}
	}
	if err := normalizeSensitiveConfiguration(items); err != nil {
		return false, fmt.Errorf("%w：%s", errConfigInput, err)
	}
	return preview, store.ApplyApplication(items, !preview)
}

func writeConfigurationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errConfigInput):
		writeAPIError(w, 400, 400, err.Error())
	case errors.Is(err, config.ErrInvalidConfigPath), errors.Is(err, config.ErrInvalidApplication):
		writeAPIError(w, 400, 400, "配置键或管理员认证配置无效")
	default:
		writeAPIError(w, 500, 1, "配置保存失败")
	}
}

func ApplicationConfigCommand(path, action string, in io.Reader, out io.Writer) error {
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	store := config.NewStore(path)
	encoder := json.NewEncoder(out)
	switch action {
	case "read":
		snapshot, err := store.Snapshot()
		if err != nil {
			return err
		}
		return encoder.Encode(snapshot)
	case "update":
		fields, err := configurationFields(in, true)
		if err != nil {
			return err
		}
		if _, err = applyConfiguration(store, path, fields); err != nil {
			return encoder.Encode(map[string]any{"code": 1, "msg": "配置校验或保存失败"})
		}
		return encoder.Encode(map[string]any{"code": 0})
	default:
		return errors.New("unknown application configuration action")
	}
}
