package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"github.com/0xforee/nas-tools/backend/internal/browserruntime"
	"github.com/0xforee/nas-tools/backend/internal/builtinindexer"
	"github.com/0xforee/nas-tools/backend/internal/externalindexer"
	"github.com/0xforee/nas-tools/backend/internal/indexercatalog"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
)

func (service *nativeExternalResourceSearch) searchBuiltinPage(ctx context.Context, selected map[string]bool, keyword string, page *int, classic *classicIndexerQuery) ([]externalindexer.Resource, error) {
	if page != nil && len(selected) != 1 {
		return nil, errNativeSearchSelection
	}
	if service.catalogPath == "" || service.sites == nil || service.config == nil {
		return nil, errors.New("native builtin indexers are unavailable")
	}
	catalog, err := indexercatalog.Load(service.catalogPath)
	if err != nil {
		return nil, err
	}
	sites, err := service.sites.List(ctx)
	if err != nil {
		return nil, err
	}
	configuration, err := service.config.Snapshot()
	if err != nil {
		return nil, err
	}

	public := truthy(objectValue(configuration["laboratory"])["show_more_sites"])
	results := []externalindexer.Resource{}
	seen := map[string]bool{}
	request := builtinSearchRequest{configuration: configuration, public: public, keyword: keyword, page: page, classic: classic, now: time.Now()}
	for _, definition := range catalog.Indexers {
		if !selected[definition.ID] || seen[definition.ID] {
			continue
		}
		seen[definition.ID] = true
		originalSite, configured, err := configuredIndexerSite(definition, sites)
		if err != nil {
			return nil, err
		}

		if configured {
			definition.Name = originalSite.Name
		}
		if !classic.accepts(definition.Name) {
			continue
		}

		if classic != nil {
			if definition.Language == "en" && strings.ContainsFunc(keyword, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
				continue
			}

			if configured {
				classic.sites[definition.ID] = originalSite
			}
		}
		started := time.Now()
		items, err := service.searchBuiltinSite(ctx, catalog, definition, originalSite, configured, request, 2000-len(results))
		if page != nil || classic != nil {
			if statErr := service.sites.RecordBuiltinRequest(ctx, definition.Name, started, err == nil); statErr != nil {
				slog.Warn("could not record site resource request statistics")
			}
		}
		if err != nil {
			if classic == nil || ctx.Err() != nil {
				return nil, err
			}
			classic.failed = err
			continue
		}
		results = append(results, items...)
		if len(results) > 2000 || len(results) == 2000 && len(seen) < len(selected) {
			return nil, errors.New("builtin search capacity exceeded")
		}
	}
	if len(seen) != len(selected) {
		return nil, errors.New("selected builtin indexer is unavailable")
	}
	return results, nil
}

type builtinSearchRequest struct {
	configuration map[string]any
	public        bool
	keyword       string
	page          *int
	classic       *classicIndexerQuery
	now           time.Time
}

func (service *nativeExternalResourceSearch) searchBuiltinSite(ctx context.Context, catalog indexercatalog.Catalog, definition indexercatalog.Definition, originalSite siteconfig.Site, configured bool, request builtinSearchRequest, remaining int) ([]externalindexer.Resource, error) {
	cookie, key := originalSite.Cookie, originalSite.APIKey
	configuration, keyword, page, classic := request.configuration, request.keyword, request.page, request.classic
	app := objectValue(configuration["app"])
	authenticated := cookie != ""
	if definition.Parser == "MTeamSpider" {
		authenticated = key != ""
	}
	if page != nil {
		if !configured || (definition.Parser != "" && definition.Parser != "HaiDanSpider" && definition.Parser != "RenderSpider" && definition.Parser != "TorrentLeech" && definition.Parser != "MTeamSpider" && definition.Parser != "TNodeSpider") {
			return nil, builtinindexer.ErrConfig
		}
	}
	if (!definition.Public || !request.public) && (!configured || !authenticated) {
		return nil, errors.New("selected tracker requires a configured session")
	}
	options, ua, err := indexerSiteSettings(originalSite.Note, app)
	if err != nil {
		return nil, err
	}
	if definition.Parser == "MTeamSpider" || definition.Parser == "TNodeSpider" || definition.Parser == "TorrentLeech" {
		transport := service.transport
		if truthy(options["proxy"]) || options["proxy"] == "Y" {
			transport, err = siteProxyTransport(transport, objectValue(app["proxies"]), "https")
			if err != nil {
				return nil, err
			}
		}
		var items []externalindexer.Resource
		if configured {
			if err := service.siteLimits.Wait(ctx, service.sites, originalSite.ID); err != nil {
				return nil, err
			}
		}
		number := 0
		if page != nil {
			number = *page
		}
		if definition.Parser == "TorrentLeech" {
			items, err = builtinindexer.SearchTorrentLeech(ctx, definition, cookie, ua, keyword, number, transport)
		} else if definition.Parser == "TNodeSpider" {
			siteLimit := 100
			if classic != nil || page != nil {
				siteLimit, err = catalogPageLimit(configuration)
				if err != nil {
					return nil, err
				}
			}
			if page == nil {
				items, err = builtinindexer.SearchTNode(ctx, definition, cookie, ua, keyword, 0, siteLimit, transport)
			} else {
				items, err = builtinindexer.BrowseTNode(ctx, definition, cookie, ua, keyword, number, siteLimit, transport)
			}
		} else if page == nil {
			items, err = builtinindexer.SearchMTeam(ctx, definition, key, ua, keyword, 0, transport)
		} else {
			var query *string
			if keyword != "" {
				query = &keyword
			}
			items, err = builtinindexer.BrowseMTeam(ctx, definition, key, ua, query, number, transport)
		}
		if err != nil {
			return nil, err
		}
		for i := range items {
			items[i].Public = definition.Public
		}
		return items, nil
	}
	empty, err := catalogEmptySelector(options)
	if err != nil {
		return nil, err
	}
	var plan builtinindexer.Plan
	limit := remaining
	if page == nil {
		if classic != nil {
			pageLimit, err := catalogPageLimit(configuration)
			if err != nil {
				return nil, err
			}
			limit = min(limit, pageLimit)
		}
		kind := ""
		if classic != nil {
			kind = classic.kind
		}
		plan, err = builtinindexer.Build(definition, keyword, 0, kind)
	} else {
		limit, err = catalogPageLimit(configuration)
		if err != nil {
			return nil, err
		}
		plan, err = builtinindexer.BuildResourcePage(definition, keyword, *page)
	}
	if err != nil {
		return nil, err
	}
	transport := service.transport
	if truthy(options["proxy"]) || options["proxy"] == "Y" {
		transport, err = siteProxyTransport(transport, objectValue(app["proxies"]), plan.URL.Scheme)
		if err != nil {
			return nil, err
		}
	}
	var body []byte
	var session *browserruntime.Session
	if shouldRenderCatalog(plan, options) {
		browser := siteBrowser{renderer: service.browser, sites: service.sites, config: service.config, limits: service.siteLimits, transport: service.transport}
		rendered, private, e := browser.renderCatalog(ctx, originalSite, configuration, plan, empty, service.catalogPath, catalog)
		if e != nil {
			return nil, e
		}
		body, session = rendered.HTML, private
	} else {
		if configured {
			if err := service.siteLimits.Wait(ctx, service.sites, originalSite.ID); err != nil {
				return nil, err
			}
		}
		body, err = builtinindexer.Fetch(ctx, plan, cookie, ua, transport)
	}
	if err != nil {
		return nil, err
	}
	items, err := builtinindexer.ParseResults(ctx, plan, body, builtinindexer.ResultOptions{Now: request.now, Limit: limit, EmptySelector: empty})
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i].Public = definition.Public
		items[i].Browser = session
	}
	return items, nil
}

func configuredIndexerSite(definition indexercatalog.Definition, sites []siteconfig.Site) (siteconfig.Site, bool, error) {
	domain := indexercatalog.Domain(definition.Domain)
	var matched siteconfig.Site
	for _, site := range sites {
		address := site.SignURL
		if address == "" {
			address = site.RSSURL
		}
		if indexercatalog.Domain(address) != domain {
			continue
		}
		if matched.ID != 0 {
			return siteconfig.Site{}, false, errors.New("multiple configured sites match selected indexer")
		}
		matched = site
	}
	return matched, matched.ID != 0, nil
}

func indexerSiteSettings(note string, app map[string]any) (map[string]any, string, error) {
	var options map[string]any
	if note != "" && (len(note) > 64<<10 || json.Unmarshal([]byte(note), &options) != nil) {
		return nil, "", errors.New("invalid tracker request settings")
	}
	ua := text(app["user_agent"])
	if value, exists := options["ua"]; exists {
		var ok bool
		ua, ok = value.(string)
		if !ok {
			return nil, "", builtinindexer.ErrConfig
		}
	}
	if ua == "" {
		ua = "Mozilla/5.0 (compatible; NAS-Tools-Go)"
	}
	return options, ua, nil
}
