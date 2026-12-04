package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"

	"github.com/0xforee/nas-tools/backend/internal/filterconfig"
)

type serviceDiagnostic func(context.Context, url.Values) (map[string]any, *recognitionFailure)

func (run serviceDiagnostic) serveForm(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if r.ParseForm() != nil {
		writeAPIError(w, 400, 400, "诊断参数无效")
		return
	}
	reply, failure := run(r.Context(), r.Form)
	if failure != nil {
		writeAPIError(w, failure.status, failure.status, failure.message)
		return
	}
	writeJSON(w, 200, reply)
}

func (run serviceDiagnostic) classic(auth *nativeAuthentication) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := auth.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
			writeAPIError(w, 401, 401, "登录状态无效或已过期")
			return
		}
		writeJSON(w, 200, run.classicResult(r.Context(), r.Body))
	}
}

func (run serviceDiagnostic) classicResult(ctx context.Context, in io.Reader) map[string]any {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return map[string]any{"code": -1, "msg": "诊断参数无效"}
	}
	form := url.Values{}
	for _, key := range []string{"name", "title", "subtitle", "size", "rulegroup"} {
		switch v := fields[key].(type) {
		case nil:
		case string:
			form.Set(key, v)
		case json.Number:
			if key == "size" || key == "rulegroup" {
				form.Set(key, v.String())
				continue
			}
			return map[string]any{"code": -1, "msg": "诊断参数无效"}
		default:
			return map[string]any{"code": -1, "msg": "诊断参数无效"}
		}
	}
	result, failure := run(ctx, form)
	if failure != nil {
		return map[string]any{"code": -1, "msg": failure.message}
	}
	return result
}

func (api ruleTestAPI) groups(w http.ResponseWriter, r *http.Request) {
	if api.filters == nil {
		writeAPIError(w, 503, 503, "过滤规则暂不可用")
		return
	}
	groups, err := nativeFilterOptions(r.Context(), api.filters)
	if err != nil {
		writeAPIError(w, 500, 500, "读取过滤规则组失败")
		return
	}
	writeJSON(w, 200, groups)
}

func ServiceTestCommand(ctx context.Context, path, cmd, template string, in io.Reader, out io.Writer) error {
	return withMediaCatalog(path, func(catalog mediaTitleCatalog) error {
		var run serviceDiagnostic
		switch cmd {
		case "name_test":
			if catalog.categories.defaultPath == "" {
				catalog.categories.defaultPath = template
			}
			run = (mediaNameAPI{service: catalog.service, categories: catalog.categories}).testName
		case "rule_test":
			filters, err := filterconfig.Open(catalog.service.databasePath)
			if err != nil {
				return err
			}
			defer filters.Close()
			run = (ruleTestAPI{filters: filters, words: catalog.service.words}).testRule
		default:
			return errors.New("unknown service diagnostic")
		}
		return json.NewEncoder(out).Encode(run.classicResult(ctx, in))
	})
}
