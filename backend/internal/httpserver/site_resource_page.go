package httpserver

import (
	"context"
	"errors"

	"log/slog"
	"net/http"
	"net/url"

	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/browserruntime"
	"github.com/0xforee/nas-tools/backend/internal/builtinindexer"
	"github.com/0xforee/nas-tools/backend/internal/externalindexer"
	"github.com/0xforee/nas-tools/backend/internal/indexercatalog"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
)

// Old clients post an indexer ID. The site page also uses the catalog domain.
// Only the matching catalog entry can choose where the stored credentials go.
func matchPageIndexer(catalog indexercatalog.Catalog, id string) (indexercatalog.Definition, error) {
	domain := indexercatalog.Domain(id)
	var found indexercatalog.Definition
	for _, item := range catalog.Indexers {
		host := indexercatalog.Domain(item.Domain)
		if item.ID != id && !(host != "" && (host == domain || strings.EqualFold(host, id))) {
			continue
		}
		if found.ID != "" {
			return found, errors.New("站点标识匹配多条目录记录")
		}
		found = item
	}
	if found.ID == "" {
		return found, errors.New("未找到站点索引器")
	}
	return found, nil
}

type sitePageQuery struct {
	ID      string
	Page    int
	Keyword *string
}

func parseSitePage(v url.Values) (sitePageQuery, error) {
	q := sitePageQuery{ID: strings.TrimSpace(v.Get("id"))}
	if q.ID == "" {
		q.ID = strings.TrimSpace(v.Get("site"))
	}
	if q.ID == "" {
		return q, errors.New("请选择站点")
	}
	if raw := v.Get("page"); raw != "" {
		page, err := strconv.Atoi(raw)
		if err != nil || page < 0 || page > 10000 {
			return q, errors.New("页码无效")
		}
		q.Page = page
	}
	if v.Has("keyword") {
		k := v.Get("keyword")
		if len(k) > 1024 {
			return q, errors.New("关键词过长")
		}
		q.Keyword = &k
	}
	return q, nil
}

func (s *nativeExternalResourceSearch) siteResourcePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims, err := s.auth.service.VerifyToken(r.Header.Get("Authorization"))
	if err != nil {
		writeAPIError(w, 401, 401, "登录已过期")
		return
	}
	user, err := s.auth.service.FindUser(r.Context(), claims.Username)
	if err != nil {
		writeAPIError(w, 401, 401, "当前账户不可用")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		err = r.ParseMultipartForm(128 << 10)
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
	} else {
		err = r.ParseForm()
	}
	if err != nil {
		writeAPIError(w, 400, 400, "站点资源表单无效")
		return
	}
	q, err := parseSitePage(r.PostForm)
	if err != nil {
		writeAPIError(w, 400, 400, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	external := strings.HasSuffix(q.ID, "-jackett") || strings.HasSuffix(q.ID, "-prowlarr")
	var catalog indexercatalog.Catalog
	var def indexercatalog.Definition
	if !external {
		var e error
		catalog, e = indexercatalog.Load(s.catalogPath)
		if e != nil {
			writeAPIError(w, 503, 503, "站点目录不可用")
			return
		}
		def, e = matchPageIndexer(catalog, q.ID)
		if e != nil {
			writeAPIError(w, 400, 400, e.Error())
			return
		}
	}
	var rows []any
	native := r.URL.Path == "/api/v1/site/browse"
	if !native && !external && (def.Parser == "MTeamSpider" || def.Parser == "TNodeSpider") {
		rows, err = s.readSiteResourcePage(ctx, catalog, def, q.Page, q.Keyword)
	} else {
		if !slices.Contains(user.Permissions, "资源搜索") && !(native && !external && slices.Contains(user.Permissions, "站点管理")) {
			writeAPIError(w, 403, 403, "需要资源搜索权限")
			return
		}
		var items []externalindexer.Resource
		keyword := r.PostForm.Get("keyword")
		if external {
			items, err = s.fetchSelectedResources(ctx, keyword, []string{q.ID}, &q.Page, nil)
		} else {
			items, err = s.searchBuiltinPage(ctx, map[string]bool{def.ID: true}, keyword, &q.Page, nil)
		}
		if err == nil {
			rows, err = s.cachedSitePage(items, strconv.FormatInt(user.ID, 10)+":"+user.Name)
		}
	}
	if err != nil || (!native && !external && len(rows) == 0) {
		writeJSON(w, 200, map[string]any{"code": 1, "success": false, "message": "获取站点资源出现错误，无法连接到站点！", "data": map[string]any{}})
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "message": "", "data": map[string]any{"data": rows}})
}

func (s *nativeExternalResourceSearch) readSiteResourcePage(ctx context.Context, catalog indexercatalog.Catalog, def indexercatalog.Definition, page int, keyword *string) ([]any, error) {
	sites, err := s.sites.List(ctx)
	if err != nil {
		return nil, err
	}
	site, found, err := configuredIndexerSite(def, sites)
	if err != nil || !found {
		return nil, builtinindexer.ErrConfig
	}
	cfg, err := s.config.Snapshot()
	if err != nil {
		return nil, err
	}
	app := objectValue(cfg["app"])
	options, ua, err := indexerSiteSettings(site.Note, app)
	if err != nil {
		return nil, err
	}
	q := builtinindexer.ResourcePageRequest{ID: def.ID, Name: site.Name, Domain: def.Domain, UA: ua, Page: page, Keyword: keyword, Limit: 100}
	if def.Parser == "MTeamSpider" {
		q.APIKey = site.APIKey
		if q.APIKey == "" {
			return nil, builtinindexer.ErrConfig
		}
	} else {
		q.Cookie = site.Cookie
		if q.Cookie == "" {
			return nil, builtinindexer.ErrConfig
		}
		if raw := text(objectValue(cfg["pt"])["site_search_result_num"]); raw != "" && raw != "0" {
			q.Limit, err = strconv.Atoi(raw)
			if err != nil || q.Limit < 1 {
				return nil, builtinindexer.ErrConfig
			}
		}
	}
	if truthy(options["proxy"]) || options["proxy"] == "Y" {
		proxy := text(objectValue(app["proxies"])["https"])
		q.Proxy = &proxy
	}
	var rows []any
	started := time.Now()
	switch def.Parser {
	case "MTeamSpider", "TNodeSpider", "TorrentLeech":
		if err := s.siteLimits.Wait(ctx, s.sites, site.ID); err != nil {
			return nil, err
		}
		rows, err = builtinindexer.ResourcePage(ctx, def.Parser, q, s.transport)
	default:
		rows, err = s.classicCatalogRows(ctx, catalog, def, site, cfg, options, ua, page, keyword)
	}
	if recordErr := s.sites.RecordBuiltinRequest(ctx, site.Name, started, err == nil); recordErr != nil {
		slog.Warn("could not record site resource request statistics")
	}
	return rows, err
}

// Classic clients need the catalog's original columns for filtering, display and download.
func (s *nativeExternalResourceSearch) classicCatalogRows(ctx context.Context, catalog indexercatalog.Catalog, def indexercatalog.Definition, site siteconfig.Site, cfg, options map[string]any, ua string, page int, keyword *string) ([]any, error) {
	limit, err := catalogPageLimit(cfg)
	if err != nil {
		return nil, err
	}
	q := builtinindexer.CatalogPageRequest{Definition: def, Page: page, Limit: limit}
	if keyword != nil {
		q.Keyword = *keyword
	}
	plan, err := builtinindexer.CatalogPlan(q)
	if err != nil {
		return nil, err
	}
	if shouldRenderCatalog(plan, options) {
		empty, err := catalogEmptySelector(options)
		if err != nil {
			return nil, err
		}
		reader := siteBrowser{s.browser, s.sites, s.config, s.siteLimits, s.transport}
		result, _, err := reader.renderCatalog(ctx, site, cfg, plan, empty, s.catalogPath, catalog)
		if err != nil {
			return nil, err
		}
		html := string(result.HTML)
		q.HTML = &html
	} else {
		if browserruntime.Origin(defaultString(site.SignURL, site.RSSURL)) != browserruntime.Origin(def.Domain) {
			return nil, browserruntime.ErrScope
		}
		q.Cookie, q.UA = site.Cookie, ua
		if truthy(options["proxy"]) || options["proxy"] == "Y" {
			v := text(objectValue(objectValue(cfg["app"])["proxies"])[plan.URL.Scheme])
			q.Proxy = &v
		}
		if err := s.siteLimits.Wait(ctx, s.sites, site.ID); err != nil {
			return nil, err
		}
	}
	return builtinindexer.CatalogPage(ctx, q, s.transport)
}

// External enclosure and details URLs can both carry the provider's API key.
// The existing downloads endpoint accepts the owner-bound resourceId.
func (s *nativeExternalResourceSearch) cachedSitePage(items []externalindexer.Resource, owner string) ([]any, error) {
	ids, err := s.resources.Put(owner, items)
	if err != nil {
		return nil, err
	}
	rows := make([]any, 0, len(items))
	for i, item := range items {
		rows = append(rows, map[string]any{
			"resourceId": ids[i], "indexer": item.Indexer, "indexer_id": item.IndexerID,
			"title": item.Title, "size": item.Size, "seeders": item.Seeders, "peers": item.Peers,
			"description": item.Description, "freeleech": item.Freeleech, "imdbid": item.IMDbID,
			"downloadvolumefactor": item.DownloadFactor, "uploadvolumefactor": item.UploadFactor,
		})
	}
	return rows, nil
}
