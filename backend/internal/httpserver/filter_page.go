package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/filterconfig"
)

const filterPageLimit = 2 << 20

var filterPageActions = map[string]string{
	"get_filterrules":         "list",
	"restore_filtergroup":     "group/restore",
	"add_filtergroup":         "group/add",
	"set_default_filtergroup": "group/default",
	"del_filtergroup":         "group/delete",
	"add_filterrule":          "rule/update",
	"del_filterrule":          "rule/delete",
	"filterrule_detail":       "rule/info",
	"share_filtergroup":       "rule/share",
	"import_filtergroup":      "rule/import",
}

func filterPageFields(in io.Reader) (url.Values, error) {
	var data map[string]any
	input := &io.LimitedReader{R: in, N: filterPageLimit + 1}
	decoder := json.NewDecoder(input)
	decoder.UseNumber()
	err := decoder.Decode(&data)
	if err != nil && err != io.EOF || decoder.Decode(new(any)) != io.EOF || input.N == 0 {
		return nil, errors.New("过滤规则参数格式错误")
	}
	fields := url.Values{}
	for key, value := range data {
		if key == "init_rulegroups" || value == nil {
			continue
		}
		add := func(v any) bool {
			switch s := v.(type) {
			case string:
				fields.Add(key, s)
			case json.Number:
				fields.Add(key, s.String())
			default:
				return false
			}
			return true
		}
		if list, ok := value.([]any); ok && key == "groupids" {
			for _, v := range list {
				if !add(v) {
					return nil, errors.New("模板编号无效")
				}
			}
		} else if !add(value) {
			return nil, errors.New("过滤规则字段格式错误")
		}
	}
	return fields, nil
}

func (api filterConfigurationAPI) classicResult(ctx context.Context, command string, in io.Reader) map[string]any {
	fields, err := filterPageFields(in)
	action := filterPageActions[command]
	code := -1
	if action == "rule/share" || action == "rule/import" {
		code = 1
	}
	if err != nil {
		return map[string]any{"code": code, "msg": err.Error()}
	}
	if action == "group/add" && fields.Get("default") == "" {
		fields.Set("default", "N")
	}
	if action == "rule/update" && fields.Get("rule_pri") == "" {
		fields.Set("rule_pri", "0")
	}
	data, failure := api.execute(ctx, action, fields)
	if failure != nil {
		return map[string]any{"code": code, "msg": failure.message}
	}
	data["code"] = 0
	if action == "rule/import" {
		data["msg"] = ""
	}
	return data
}

func (api filterConfigurationAPI) classicHandler(command string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if api.authorized(w, r) {
			writeJSON(w, 200, api.classicResult(r.Context(), command, r.Body))
		}
	}
}

func FilterPageCommand(ctx context.Context, path, command string, in io.Reader, out io.Writer) error {
	if filterPageActions[command] == "" && command != "groups" {
		return errors.New("未知过滤规则操作")
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	openStore := filterconfig.OpenWritable
	if command == "groups" {
		openStore = filterconfig.Open
	}
	store, err := openStore((config.Application{Path: path}).UserDatabasePath())
	if err != nil {
		return err
	}
	defer store.Close()
	if command == "groups" {
		groups, err := store.Groups(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(groups)
	}
	api := filterConfigurationAPI{store: store}
	return json.NewEncoder(out).Encode(api.classicResult(ctx, command, in))
}
