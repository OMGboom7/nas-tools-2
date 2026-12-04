package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/browserruntime"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
)

var siteFormActions = map[string]func(siteService, context.Context, url.Values, bool) (map[string]any, *siteFailure){
	"get_sites":   siteService.listSiteForm,
	"get_site":    siteService.infoSiteForm,
	"update_site": siteService.updateSiteForm,
	"del_site":    siteService.deleteSiteForm,
	"test_site":   siteService.testSiteForm,
}

func classicSiteForm(in io.Reader) (url.Values, error) {
	data, err := decodeBrushFields(in)
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	for key, value := range data {
		if value == nil {
			continue
		}
		switch key {
		case "basic", "rss", "brush", "statistic":
			// The classic JSON command tests whether a string is nonempty.
			enabled := truthy(value)
			if s, ok := value.(string); ok {
				enabled = s != ""
			}
			if enabled {
				form.Set(key, "1")
			}
		case "site_note":
			if s, ok := value.(string); ok {
				form.Set(key, s)
				continue
			}
			if _, ok := value.(map[string]any); !ok {
				return nil, errors.New("invalid site attributes")
			}
			raw, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			form.Set(key, string(raw))
		default:
			switch v := value.(type) {
			case string:
				form.Set(key, v)
			case json.Number:
				form.Set(key, v.String())
			default:
				return nil, errors.New("invalid site field")
			}
		}
	}
	return form, nil
}

func (service siteService) siteFormResult(ctx context.Context, action string, form url.Values, classic bool) (map[string]any, *siteFailure) {
	if service.store == nil || action == "test_site" && service.configStore == nil {
		return nil, &siteFailure{503, "站点配置不可用"}
	}
	if classic && form.Get("id") == "" {
		switch action {
		case "get_site":
			return map[string]any{"code": 0, "site": []any{}, "site_free": false, "site_2xfree": false, "site_hr": false}, nil
		case "del_site":
			return map[string]any{"code": 0}, nil
		case "test_site":
			return map[string]any{"code": -1, "msg": "站点不存在", "time": 0}, nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result, failure := siteFormActions[action](service, ctx, form, classic)
	if classic {
		if failure != nil {
			switch action {
			case "test_site":
				return map[string]any{"code": -1, "msg": failure.message, "time": 0}, nil
			case "del_site":
				return map[string]any{"code": false, "msg": failure.message}, nil
			}
			return map[string]any{"code": 400, "msg": failure.message}, nil
		}
		delete(result, "success")
	}
	return result, failure
}

func (service siteService) siteFormHandler(action string, auth *nativeAuthentication) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		classic := r.URL.Path == "/do"
		var form url.Values
		if classic {
			if _, err := auth.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
				writeAPIError(w, 401, 401, "登录已过期")
				return
			}
			var err error
			form, err = classicSiteForm(r.Body)
			if err != nil {
				writeAPIError(w, 400, 400, "站点操作格式无效")
				return
			}
			if !(action == "get_sites" && form.Get("basic") == "1") && !auth.requirePermission(w, r, "站点管理") {
				return
			}
		} else {
			if !parseSiteForm(w, r) {
				return
			}
			form = r.Form
		}
		result, failure := service.siteFormResult(r.Context(), action, form, classic)
		if failure != nil {
			writeAPIError(w, failure.status, failure.status, failure.message)
			return
		}
		writeJSON(w, 200, result)
	}
}

// SiteManagementCommand serves the old Flask callers from the same database
// and operations as the native server. Credentials travel over stdin/stdout.
func SiteManagementCommand(ctx context.Context, path, catalog, action string, in io.Reader, out io.Writer) error {
	if siteFormActions[action] == nil && action != "set-cookie" {
		return errors.New("unknown site operation")
	}
	form, err := classicSiteForm(in)
	if err != nil {
		return err
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	store, err := siteconfig.Open((config.Application{Path: path}).UserDatabasePath())
	if err != nil {
		return err
	}
	defer store.Close()
	if action == "set-cookie" {
		id, err := strconv.ParseInt(form.Get("id"), 10, 64)
		if err != nil || id <= 0 || !form.Has("cookie") {
			return errors.New("invalid cookie update")
		}
		if err := store.UpdateCookieAndAgent(ctx, id, form.Get("cookie"), form.Get("ua")); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(map[string]any{"code": 0})
	}
	service := siteService{store: store, catalogPath: catalog, configStore: config.NewStore(path), client: &http.Client{}, siteLimits: &siteRequestLimiter{}}
	if action == "test_site" {
		cfg, err := config.FromEnv()
		if err != nil {
			return err
		}
		service.browser = browserruntime.New(cfg.BrowserBinary)
	}
	result, failure := service.siteFormResult(ctx, action, form, true)
	if failure != nil {
		return errors.New(failure.message)
	}
	return json.NewEncoder(out).Encode(result)
}
