package httpserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/0xforee/nas-tools/backend/internal/indexercatalog"
)

func siteRuleFlags(path, address string) (map[string]any, error) {
	var catalog indexercatalog.Catalog
	if path != "" && address != "" {
		var err error
		catalog, err = indexercatalog.Load(path)
		if err != nil {
			return nil, err
		}
	}
	return map[string]any{"site_free": catalog.HasTrackerRule(address, "FREE"), "site_2xfree": catalog.HasTrackerRule(address, "2XFREE"), "site_hr": catalog.HasTrackerRule(address, "HR")}, nil
}

func (s statsReadService) siteDisplayFields(ctx context.Context, action string, in legacyStatsInput) (map[string]any, error) {
	if action == "check_site_attr" {
		if s.catalogPath == "" && in.URL != "" {
			return nil, errors.New("缺少站点规则目录")
		}
		return siteRuleFlags(s.catalogPath, in.URL)
	}
	icons, err := s.store.Favicons(ctx, in.Name)
	if err != nil {
		return nil, err
	}
	if in.Name != "" {
		return map[string]any{"icon": icons[in.Name]}, nil
	}
	return map[string]any{"icon": icons}, nil
}

func (api *siteStatisticsAPI) siteDisplayForm(w http.ResponseWriter, r *http.Request) {
	if !api.readyForStatsRead(w) || !api.authorizeStatsRead(w, r) || !parseSiteForm(w, r) {
		return
	}
	action, field := "get_site_favicon", "name"
	if r.URL.Path == "/api/v1/site/check" {
		action, field = "check_site_attr", "url"
	}
	if !r.PostForm.Has(field) {
		writeAPIError(w, 400, 400, "缺少站点查询参数")
		return
	}
	in := legacyStatsInput{Name: r.PostForm.Get("name"), URL: r.PostForm.Get("url")}
	fields, err := api.reads().siteDisplayFields(r.Context(), action, in)
	if err != nil {
		writeAPIError(w, 503, 503, "站点资料读取失败")
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "message": "", "data": fields})
}
