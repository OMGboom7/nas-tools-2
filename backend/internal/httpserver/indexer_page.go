package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/browserruntime"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/indexercatalog"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

type indexerPageAPI struct {
	service subscriptionService
	search  *nativeExternalResourceSearch
}

func (api indexerPageAPI) result(ctx context.Context, action string, in io.Reader) (map[string]any, error) {
	switch action {
	case "get_indexers":
		opts, handled, err := api.service.nativeIndexerOptions(ctx)
		if err != nil {
			return nil, err
		}
		if !handled {
			return nil, errors.New("索引器配置不可用")
		}
		return map[string]any{"code": 0, "indexers": legacyPayload(opts)["indexers"]}, nil
	case "get_indexer_statistics":
		items, err := api.service.sites.IndexerStatistics(ctx)
		if err != nil {
			return nil, err
		}
		dataset := [][]any{{"indexer", "avg"}}
		for _, item := range items {
			dataset = append(dataset, []any{item.Name, item.Average})
		}
		return map[string]any{"code": 0, "data": items, "dataset": dataset}, nil
	case "configured_indexers":
		catalog, err := indexercatalog.Load(api.service.catalogPath)
		if err != nil {
			return nil, err
		}
		sites, err := api.service.sites.List(ctx)
		if err != nil {
			return nil, err
		}
		ids := make([]string, 0, len(catalog.Indexers))
		for _, item := range catalog.Indexers {
			ids = append(ids, item.ID)
		}
		opts := []map[string]any{}
		for _, item := range catalog.Selected(sites, ids, false) {
			opts = append(opts, map[string]any{"id": item.ID, "domain": item.Domain, "name": item.Name, "public": false})
		}
		return map[string]any{"code": 0, "indexers": opts}, nil
	case "list_site_resources":
		form, err := classicSiteForm(in)
		if err != nil {
			return nil, err
		}
		q, err := parseSitePage(form)
		if err != nil {
			return map[string]any{"code": 1, "msg": err.Error()}, nil
		}
		catalog, err := indexercatalog.Load(api.service.catalogPath)
		if err != nil {
			return nil, err
		}
		def, err := matchPageIndexer(catalog, q.ID)
		if err != nil {
			return map[string]any{"code": 1, "msg": err.Error()}, nil
		}
		rows, err := api.search.readSiteResourcePage(ctx, catalog, def, q.Page, q.Keyword)
		if err != nil || len(rows) == 0 {
			return map[string]any{"code": 1, "msg": "获取站点资源出现错误，无法连接到站点！"}, nil
		}
		return map[string]any{"code": 0, "data": rows}, nil
	}
	return nil, errors.New("unknown indexer operation")
}

func (api indexerPageAPI) handler(action string, auth *nativeAuthentication) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if action == "list_site_resources" {
			if !auth.requirePermission(w, r, "站点管理") {
				return
			}
		} else if _, err := auth.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
			writeAPIError(w, 401, 401, "登录已过期")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		reply, err := api.result(ctx, action, r.Body)
		if err != nil {
			writeAPIError(w, 503, 503, "无法读取索引器数据")
			return
		}
		writeJSON(w, 200, reply)
	}
}

func IndexerPageCommand(ctx context.Context, path, catalog, action string, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	db := (config.Application{Path: path}).UserDatabasePath()
	sites, err := siteconfig.Open(db)
	if err != nil {
		return err
	}
	defer sites.Close()
	if action == "record" {
		params, err := decodeBrushFields(in)
		if err != nil {
			return err
		}
		name, kind, result := text(params["indexer"]), text(params["type"]), text(params["result"])
		seconds, err := strconv.ParseFloat(text(params["seconds"]), 64)
		if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 || name == "" || kind == "" || (result != "N" && result != "Y") {
			return errors.New("invalid indexer statistic")
		}
		if err := sites.RecordIndexer(ctx, name, kind, result, seconds); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(true)
	}
	store, err := systemconfig.Open(db)
	if err != nil {
		return err
	}
	defer store.Close()
	settings := config.NewStore(path)
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	api := indexerPageAPI{subscriptionService{sites: sites, systemConfig: store, configStore: settings, catalogPath: catalog, client: http.DefaultClient},
		&nativeExternalResourceSearch{sites: sites, system: store, config: settings, catalogPath: catalog, siteLimits: &siteRequestLimiter{}, browser: browserruntime.New(cfg.BrowserBinary)}}
	reply, err := api.result(ctx, action, in)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(reply)
}
