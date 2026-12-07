package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
)

func subscriptionPageForm(data map[string]any) (url.Values, error) {
	form := url.Values{}
	for key, raw := range data {
		switch v := raw.(type) {
		case nil:
		case bool:
			form.Set(key, strconv.Itoa(boolInt(v)))
		case string, json.Number:
			form.Set(key, text(v))
		case []any:
			if key != "season" && key != "rss_sites" && key != "search_sites" {
				return nil, errInvalidSubscriptionSelector
			}
			form[key] = []string{}
			for _, item := range v {
				switch item.(type) {
				case string, json.Number:
					form.Add(key, text(item))
				default:
					return nil, errInvalidSubscriptionSelector
				}
			}
		default:
			return nil, errInvalidSubscriptionSelector
		}
	}
	return form, nil
}

func (s subscriptionService) addSubscriptionPage(ctx context.Context, data map[string]any, classicCatalog *mediaTitleCatalog) (map[string]any, error) {
	reply := map[string]any{"code": 1, "page": data["page"], "name": data["name"], "rssid": data["rssid"]}
	fail := func(message string) (map[string]any, error) { reply["msg"] = message; return reply, nil }
	form, err := subscriptionPageForm(data)
	if err != nil {
		return fail("订阅参数格式无效")
	}
	base, err := compatSubscriptionInput(form)
	if err != nil {
		return fail(err.Error())
	}
	if _, ok := data["rss_sites"].([]any); ok {
		base.RSSSites = form["rss_sites"]
	}
	if _, ok := data["search_sites"].([]any); ok {
		base.SearchSites = form["search_sites"]
	}
	if form.Get("in_form") != "manual" {
		if err := s.applyCompatSubscriptionDefaults(ctx, &base); err != nil {
			return nil, err
		}
	}
	seasons := []string{base.Season}
	if _, multi := data["season"].([]any); multi {
		seasons = form["season"]
		if len(seasons) == 0 || len(seasons) > 1 && (base.Type != "TV" || base.ID != "") {
			return fail("请选择有效的订阅季")
		}
		// The classic season picker does not apply per-season episode overrides.
		base.TotalEpisodes, base.CurrentEpisode = nil, nil
	}
	result, failure := s.saveSubscriptionSeasons(ctx, base, seasons, classicCatalog)
	if failure != nil {
		if failure.status == 409 {
			reply["code"] = 9
		}
		return fail(failure.message)
	}
	if classicCatalog != nil {
		reply["events"] = result.events
	}
	reply["code"], reply["msg"], reply["rssid"] = 0, "添加订阅成功", result.id
	return reply, nil
}

type subscriptionBatch struct {
	id     int64
	events []map[string]any
}

func (s subscriptionService) saveSubscriptionSeasons(ctx context.Context, base subscriptionUpsertRequest, seasons []string, classicCatalog *mediaTitleCatalog) (subscriptionBatch, *recognitionFailure) {
	type prepared struct {
		input        subscriptionUpsertRequest
		metadata     *nativeSubscriptionMetadata
		classicMedia map[string]any
	}
	items := make([]prepared, 0, len(seasons))
	var first *nativeSubscriptionMetadata
	for _, season := range seasons {
		input := base
		input.Season = season
		if msg := validateSubscription(&input); msg != "" {
			return subscriptionBatch{}, &recognitionFailure{400, msg}
		}
		var metadata *nativeSubscriptionMetadata
		if first != nil {
			// All seasons use the same resolved series and the same TMDB snapshot.
			input.MediaID = first.ID
			var err error
			metadata, err = subscriptionMetadataFromJSON(input, first.detail, map[string]any{"tmdb_image_url": first.imageBase})
			if err != nil {
				return subscriptionBatch{}, &recognitionFailure{400, "订阅季的剧集资料不可用"}
			}
		} else {
			var failure *recognitionFailure
			input, metadata, failure = s.prepareSubscription(ctx, input)
			if failure != nil {
				return subscriptionBatch{}, failure
			}
			first = metadata
		}
		item := prepared{input: input, metadata: metadata}
		if classicCatalog != nil {
			media, err := classicCatalog.subscriptionEventMedia(ctx, input, metadata)
			if err != nil {
				return subscriptionBatch{}, &recognitionFailure{502, "订阅媒体资料不可用"}
			}
			item.classicMedia = media
		}
		items = append(items, item)
	}
	db, err := s.openNativeSubscriptionWriteDatabase()
	if err != nil {
		return subscriptionBatch{}, &recognitionFailure{502, "订阅写入失败"}
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return subscriptionBatch{}, &recognitionFailure{502, "订阅写入失败"}
	}
	defer tx.Rollback()
	events := []map[string]any{}
	var id int64
	for _, item := range items {
		var event map[string]any
		id, event, err = writeNativeSubscription(ctx, tx, item.input, item.metadata)
		if errors.Is(err, errSubscriptionAlreadyExists) {
			if base.approval != nil {
				same, lookupErr := existingApproval(ctx, tx, item.input.Type, item.metadata)
				if lookupErr != nil {
					return subscriptionBatch{}, &recognitionFailure{502, "订阅读取失败"}
				}
				if same {
					continue
				}
			}
			return subscriptionBatch{}, &recognitionFailure{409, "订阅已存在"}
		}
		if errors.Is(err, sql.ErrNoRows) {
			return subscriptionBatch{}, &recognitionFailure{404, "所编辑的订阅已不存在"}
		}
		if errors.Is(err, errInvalidSubscriptionSelector) {
			return subscriptionBatch{}, &recognitionFailure{400, "订阅编号无效"}
		}
		if err != nil {
			return subscriptionBatch{}, &recognitionFailure{502, "订阅写入失败"}
		}
		if classicCatalog != nil {
			event["media"] = item.classicMedia
			events = append(events, event)
		} else if base.approval != nil {
			err = base.approval.publish(ctx, tx, item.input.Type, id, item.metadata, event)
		} else if item.input.ID == "" {
			err = publishSubscriptionAdded(ctx, tx, item.input.Type, id, event)
		} else {
			ref := "subscription:" + item.input.Type + ":" + strconv.FormatInt(id, 10)
			err = bus.PublishSignal(ctx, tx, "subscribe.add", ref+":"+time.Now().UTC().Format(time.RFC3339Nano), ref, event)
		}
		if err != nil {
			return subscriptionBatch{}, &recognitionFailure{502, "订阅写入失败"}
		}
	}
	if err = tx.Commit(); err != nil {
		return subscriptionBatch{}, &recognitionFailure{502, "订阅写入失败"}
	}
	return subscriptionBatch{id, events}, nil
}

// Event listeners in mixed deployments consume the classic media dictionary.
func (api mediaTitleCatalog) subscriptionEventMedia(ctx context.Context, input subscriptionUpsertRequest, metadata *nativeSubscriptionMetadata) (map[string]any, error) {
	processed, err := api.service.words.Process(ctx, input.Name)
	if err != nil {
		return nil, err
	}
	options, err := mediameta.ReadLabelOptions(ctx, api.service.systemConfig)
	if err != nil {
		return nil, err
	}
	meta, err := mediameta.ParseCatalogTitle(ctx, processed.Title, options)
	if err != nil {
		return nil, err
	}
	row, ep := classicLocalTitle(input.Name, processed, meta)
	label, kind := "电影", "movie"
	if input.Type == "TV" {
		label, kind = "电视剧", "tv"
		season := input.Season
		if metadata != nil {
			season = strings.TrimPrefix(metadata.Season, "S")
		}
		if season != "" {
			n, err := strconv.Atoi(season)
			if err != nil {
				return nil, err
			}
			ep.Season, ep.EndSeason = &n, nil
		}
	}
	setCatalogType(row, label, ep)
	row["title"] = input.Name
	if metadata == nil {
		return row, nil
	}
	categories, err := api.categories.load()
	if err != nil {
		return nil, err
	}
	candidate, err := catalogTMDBCandidate(tmdbTitleChoice{Kind: kind, Info: metadata.detail}, row, ep, mediameta.EpisodeInfo{}, metadata.imageBase, categories)
	if err != nil {
		return nil, err
	}
	candidate.row["total_episodes"] = metadata.Total
	return candidate.row, nil
}

func (s subscriptionService) removeSubscriptionPage(ctx context.Context, data map[string]any) (map[string]any, error) {
	form, err := subscriptionPageForm(data)
	if _, list := data["season"].([]any); err != nil || list {
		return map[string]any{"code": 1, "msg": "订阅参数格式无效"}, nil
	}
	name := form.Get("name")
	if name != "" {
		meta, err := mediameta.Parse(name, "")
		if err != nil {
			return nil, err
		}
		name = mediameta.LookupName(mediameta.TitleNames(meta.Title))
		form.Set("name", name)
	}
	reply := map[string]any{"code": 0, "page": data["page"], "name": name}
	kind := strings.ToUpper(form.Get("type"))
	if kind == "" {
		return reply, nil
	}
	if kind == "MOV" || kind == "电影" {
		kind = "MOV"
	} else {
		kind = "TV"
	}
	if raw := form.Get("rssid"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			return map[string]any{"code": 1, "msg": "订阅编号无效"}, nil
		}
		err = s.removeNativeSubscription(ctx, kind, id, false)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	} else if err = s.removeNativeSubscriptionBySelector(ctx, kind, form); err != nil {
		if errors.Is(err, errInvalidSubscriptionSelector) {
			return map[string]any{"code": 1, "msg": "订阅季无效"}, nil
		}
		return nil, err
	}
	return reply, nil
}
