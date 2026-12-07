package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/rsstaskconfig"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
)

type subscriptionSiteLookup func(string) (map[string]bool, error)

// Resolve configured sites at most once per list and only for stored selections.
func (s subscriptionService) subscriptionSiteNames(ctx context.Context) subscriptionSiteLookup {
	cache := map[string]map[string]bool{}
	return func(k string) (map[string]bool, error) {
		if names, ok := cache[k]; ok {
			return names, nil
		}
		var values any
		var err error
		if k == "rss_sites" {
			if s.sites == nil {
				return nil, errors.New("site storage unavailable")
			}
			values, err = (siteService{store: s.sites}).nativeSiteList(ctx, true)
		} else {
			var options calendarRecord
			var handled bool
			options, handled, err = s.nativeIndexerOptions(ctx)
			if err == nil && !handled {
				return nil, errors.New("indexer options unavailable")
			}
			values = legacyPayload(options)["indexers"]
		}
		if err != nil {
			return nil, err
		}
		allowed := map[string]bool{}
		for _, opt := range normalizeNamedOptions(values) {
			allowed[opt.Label] = true
		}
		cache[k] = allowed
		return allowed, nil
	}
}

func classicSubscriptionDetail(kind string, row map[string]any, lookup subscriptionSiteLookup) (map[string]any, error) {
	detail := map[string]any{}
	for _, k := range strings.Fields("id name year tmdbid image filter_restype filter_pix filter_team filter_rule filter_include filter_exclude save_path download_setting state keyword") {
		detail[k] = row[strings.ToUpper(k)]
	}
	detail["overview"] = row["DESC"]
	detail["over_edition"] = truthy(row["OVER_EDITION"])
	detail["fuzzy_match"] = truthy(row["FUZZY_MATCH"])
	if kind == "TV" {
		for _, k := range strings.Fields("total lack total_ep current_ep season") {
			detail[k] = row[strings.ToUpper(k)]
		}
	}
	// Early databases stored subscription options together in the description column.
	var old map[string]any
	if raw := strings.TrimSpace(text(row["DESC"])); strings.HasPrefix(raw, "{") {
		if err := json.Unmarshal([]byte(raw), &old); err != nil {
			return nil, err
		}
		for _, key := range []string{"restype", "pix", "team", "rule"} {
			detail["filter_"+key] = old[key]
		}
		if kind == "TV" {
			detail["filter_include"], detail["filter_exclude"] = old["include"], old["exclude"]
			detail["total_ep"], detail["current_ep"] = old["total"], old["current"]
		}
		detail["over_edition"] = text(old["over_edition"]) == "Y"
		detail["fuzzy_match"] = text(row["TMDBID"]) == ""
		detail["save_path"], detail["download_setting"] = "", ""
	}
	var note map[string]any
	if raw := text(row["NOTE"]); raw != "" {
		if err := json.Unmarshal([]byte(raw), &note); err != nil {
			return nil, err
		}
	}
	for _, k := range []string{"poster", "vote", "release_date"} {
		detail[k] = note[k]
	}
	for _, k := range []string{"rss_sites", "search_sites"} {
		var selected []string
		if old != nil {
			if value := old[k]; value != nil {
				values, ok := value.([]any)
				if !ok {
					return nil, errors.New("invalid subscription site list")
				}
				for _, site := range values {
					name, ok := site.(string)
					if !ok {
						return nil, errors.New("invalid subscription site name")
					}
					selected = append(selected, name)
				}
			}
		} else if raw := text(row[strings.ToUpper(k)]); raw != "" {
			if err := json.Unmarshal([]byte(raw), &selected); err != nil {
				return nil, err
			}
		}
		names := []string{}
		if len(selected) > 0 {
			allowed, err := lookup(k)
			if err != nil {
				return nil, err
			}
			for _, name := range selected {
				if allowed[name] {
					names = append(names, name)
				}
			}
		}
		detail[k] = names
	}
	return detail, nil
}

var subscriptionPageCommands = map[string]bool{
	"add_rss_media": true, "remove_rss_media": true,
	"get_movie_rss_list": true, "get_tv_rss_list": true, "get_rss_history": true, "get_default_rss_setting": true,
	"delete_rss_history": true, "re_rss_history": true, "truncate_rsshistory": true,
}

func (s subscriptionService) subscriptionPage(ctx context.Context, cmd string, data map[string]any) (map[string]any, error) {
	switch cmd {
	case "add_rss_media":
		return s.addSubscriptionPage(ctx, data, nil)
	case "remove_rss_media":
		return s.removeSubscriptionPage(ctx, data)
	case "get_movie_rss_list", "get_tv_rss_list", "get_rss_history":
		db, err := s.openNativeSubscriptionDatabase(ctx)
		if err != nil {
			return nil, err
		}
		defer db.Close()
		kind := "MOV"
		if cmd == "get_tv_rss_list" {
			kind = "TV"
		}
		table := subscriptionTable(kind)
		if cmd == "get_rss_history" {
			table = "RSS_HISTORY"
		}
		rows, err := readSubscriptionRows(ctx, db, table)
		if err != nil {
			return nil, err
		}
		if table == "RSS_HISTORY" {
			return map[string]any{"code": 0, "result": subscriptionHistoryRows(rows, text(data["type"]))}, nil
		}
		lookup := s.subscriptionSiteNames(ctx)
		result := make(map[string]any, len(rows))
		for _, row := range rows {
			item, err := classicSubscriptionDetail(kind, row, lookup)
			if err != nil {
				return nil, err
			}
			result[text(row["ID"])] = item
		}
		return map[string]any{"code": 0, "result": result}, nil
	case "get_default_rss_setting":
		kind := text(data["mtype"])
		if kind == "MOV" || kind == "TV" {
			raw, err := s.systemConfig.Get(ctx, "DefaultRssSetting"+kind)
			if err != nil {
				return nil, err
			}
			var settings map[string]json.RawMessage
			if raw != "" {
				if err := json.Unmarshal([]byte(raw), &settings); err != nil {
					return nil, err
				}
			}
			if len(settings) > 0 {
				return map[string]any{"code": 0, "data": settings}, nil
			}
		}
		return map[string]any{"code": 1}, nil
	case "truncate_rsshistory":
		store, err := rsstaskconfig.Open(s.databasePath)
		if err != nil {
			return nil, err
		}
		defer store.Close()
		return map[string]any{"code": 0}, store.ClearSubscriptionCache(ctx)
	case "re_rss_history", "delete_rss_history":
		id, err := strconv.ParseInt(text(data["rssid"]), 10, 64)
		if err != nil || id <= 0 {
			return map[string]any{"code": 1, "msg": "订阅历史编号无效"}, nil
		}
		if cmd == "delete_rss_history" {
			err := s.removeNativeSubscription(ctx, "", id, true)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			return map[string]any{"code": 0}, nil
		}
		kind := text(data["type"])
		if kind != "TV" && kind != "MOV" {
			return map[string]any{"code": 1, "msg": "订阅类型无效"}, nil
		}
		_, receipt := s.redoSubscriptionHistory(ctx, kind, id, "", true)
		code, msg := receipt["code"], text(receipt["msg"])
		if msg == "" {
			msg = text(receipt["message"])
		}
		if msg == "subscription history not found" {
			msg = "订阅历史记录不存在"
		}
		if code != 0 && code != 9 {
			code = 1
		}
		return map[string]any{"code": code, "msg": msg}, nil
	default:
		return nil, errors.New("unknown subscription page command")
	}
}

func (s subscriptionService) subscriptionPageHandler(auth *nativeAuthentication, cmd string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !auth.requirePermission(w, r, "订阅管理") {
			return
		}
		data, err := decodeBrushFields(r.Body)
		if err != nil {
			writeAPIError(w, 400, 400, "订阅请求格式无效")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		result, err := s.subscriptionPage(ctx, cmd, data)
		if err != nil {
			writeAPIError(w, 502, 502, "订阅操作失败")
			return
		}
		writeJSON(w, 200, result)
	}
}

func SubscriptionPageCommand(ctx context.Context, path, catalog, cmd string, in io.Reader, out io.Writer) error {
	data, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	return withMediaCatalog(path, func(api mediaTitleCatalog) error {
		s := api.service
		if cmd == "add_rss_media" {
			ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
			defer cancel()
			reply, err := s.addSubscriptionPage(ctx, data, &api)
			if err != nil {
				return err
			}
			return json.NewEncoder(out).Encode(reply)
		}
		if cmd == "refresh-metadata" {
			result, failure := s.refreshMetadata(ctx)
			if failure != nil {
				return errors.New(failure.message)
			}
			return json.NewEncoder(out).Encode(result)
		}
		if cmd == "get_movie_rss_list" || cmd == "get_tv_rss_list" {
			s.catalogPath = catalog
			s.sites, err = siteconfig.Open(s.databasePath)
			if err != nil {
				return err
			}
			defer s.sites.Close()
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		result, err := s.subscriptionPage(ctx, cmd, data)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(result)
	})
}
