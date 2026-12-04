package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/mediaserver"
	"github.com/0xforee/nas-tools/backend/internal/mediasync"
	"github.com/0xforee/nas-tools/backend/internal/searchresults"
)

var mediaPageCommands = map[string]bool{
	"media_detail": true, "get_tvseason_list": true, "get_season_episodes": true,
	"media_similar": true, "media_recommendations": true,
}

func mediaPageFailure(msg string) map[string]any { return map[string]any{"code": 1, "msg": msg} }

func (api mediaTitleCatalog) mediaPage(ctx context.Context, op string, f map[string]any) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	id := strings.TrimSpace(text(f["tmdbid"]))
	kind := "tv"
	if displayMediaKind(text(f["type"])) == "movie" {
		kind = "movie"
	}
	switch op {
	case "media_detail":
		if !classicSelectorPresent(f["tmdbid"]) {
			return mediaPageFailure("未指定媒体ID"), nil
		}
		if !validMediaPageID(id) {
			return mediaPageFailure("无法查询到TMDB信息"), nil
		}
		match, err := api.keywordMedia(ctx, kind, id, "")
		if err != nil {
			return nil, err
		}
		if match == nil {
			return mediaPageFailure("无法查询到TMDB信息"), nil
		}
		return api.classicDetailPage(ctx, match)
	case "get_tvseason_list":
		if !validMediaPageID(id) {
			return mediaPageFailure("媒体编号无效"), nil
		}
		options, err := api.service.seasonOptions(ctx, id, text(f["title"]))
		return map[string]any{"code": 0, "seasons": options}, err
	case "get_season_episodes":
		if !classicSelectorPresent(f["tmdbid"]) {
			return mediaPageFailure("TMDBID为空"), nil
		}
		season := 1
		if f["season"] != nil {
			var err error
			season, err = strconv.Atoi(text(f["season"]))
			if err != nil || season < 0 || season > 10000 {
				return mediaPageFailure("季号无效"), nil
			}
		}
		if !numericTMDBID(id) {
			return mediaPageFailure("媒体编号无效"), nil
		}
		n, _ := strconv.ParseInt(id, 10, 64)
		return api.classicEpisodes(ctx, strconv.FormatInt(n, 10), season, text(f["title"]), text(f["year"]))
	case "media_similar", "media_recommendations":
		if !classicSelectorPresent(f["tmdbid"]) {
			return mediaPageFailure("未指定TMDBID"), nil
		}
		page, err := personCreditsPageNumber(text(f["page"]))
		if page == 0 {
			page = 1
		}
		if err != nil || page < 1 || !numericTMDBID(id) {
			return mediaPageFailure("关联媒体查询条件无效"), nil
		}
		relation := strings.TrimPrefix(op, "media_")
		rows, err := api.tmdbList(ctx, "/"+kind+"/"+id+"/"+relation, kind, page, nil, false)
		return map[string]any{"code": 0, "data": rows}, err
	default:
		return nil, errors.New("未知媒体详情操作")
	}
}

func validMediaPageID(id string) bool {
	if len(id) > 64 {
		return false
	}
	if strings.HasPrefix(id, "DB:") || strings.HasPrefix(id, "BG:") {
		id = id[3:]
	}
	return numericTMDBID(id)
}

func (api mediaTitleCatalog) classicEpisodes(ctx context.Context, id string, season int, title, year string) (map[string]any, error) {
	client, err := openTMDBPeople(api.service.configStore, api.service.client.Transport)
	if err != nil {
		return nil, err
	}
	defer client.close()
	row, err := fullTMDBDetail(ctx, client.settings, client.transport, tmdbDetailQuery{Kind: "tv", ID: id, Season: &season})
	if err != nil {
		return nil, err
	}
	items, sel, err := classicIndexedRows(row, "episodes", client.imageBase)
	if err != nil {
		return nil, err
	}
	q := searchresults.MediaQuery{Title: title, Year: year, ID: id}
	_, ids, err := searchresults.PageMediaState(ctx, api.categories.configPath, q, false, sel)
	if err != nil {
		return nil, err
	}
	setMediaPageStates(items, ids)
	return map[string]any{"code": 0, "episodes": items}, nil
}

// Both classic lists use reverse provider order and return every entry in one response.
func classicIndexedRows(row map[string]any, group, imageBase string) ([]map[string]any, []mediasync.IndexSelection, error) {
	items := []map[string]any{}
	selections := []mediasync.IndexSelection{}
	raw := slice(row[group])
	if len(raw) > 10000 {
		return nil, nil, errors.New("季集数量超出范围")
	}
	for i := len(raw) - 1; i >= 0; i-- {
		item := objectValue(raw[i])
		season, err := strconv.Atoi(text(item["season_number"]))
		if err != nil || season < 0 || season > 10000 {
			return nil, nil, errors.New("无效季号")
		}
		if group == "seasons" && season == 0 {
			continue
		}
		entry := map[string]any{"id": item["id"], "name": item["name"], "air_date": item["air_date"], "overview": item["overview"], "season_number": season}
		selection := mediasync.IndexSelection{Season: &season}
		if group == "seasons" {
			entry["episode_count"] = item["episode_count"]
			entry["poster_path"] = tmdbImageURL(imageBase, text(item["poster_path"]))
		} else {
			ep, err := strconv.Atoi(text(item["episode_number"]))
			if err != nil || ep < 0 || ep > 10000 {
				return nil, nil, errors.New("无效集号")
			}
			selection.Episode = &ep
			for _, key := range []string{"episode_number", "runtime", "production_code", "show_id", "vote_average"} {
				entry[key] = item[key]
			}
			entry["still_path"] = tmdbImageURL(imageBase, text(item["still_path"]))
		}
		items = append(items, entry)
		selections = append(selections, selection)
	}
	return items, selections, nil
}

func setMediaPageStates(rows []map[string]any, ids []*string) {
	for i, id := range ids {
		rows[i]["state"] = id != nil && *id != ""
	}
}

func classicPageFacts(row map[string]any, kind string, vote float64) []map[string]any {
	facts := []map[string]any{}
	add := func(label string, value any) {
		if text(value) != "" {
			facts = append(facts, map[string]any{label: value})
		}
	}
	if vote != 0 {
		add("评分", vote)
	}
	title, date := "original_title", "release_date"
	if kind == "tv" {
		title, date = "original_name", "first_air_date"
	}
	add("原始标题", row[title])
	add("状态", row["status"])
	add("上映日期", row[date])
	for _, field := range []struct{ key, label string }{{"revenue", "收入"}, {"budget", "成本"}} {
		if n, e := strconv.ParseInt(text(row[field.key]), 10, 64); e == nil && n > 0 {
			money := strconv.FormatInt(n, 10)
			for i := len(money) - 3; i > 0; i -= 3 {
				money = money[:i] + "," + money[i:]
			}
			add(field.label, "$"+money)
		}
	}
	add("原始语言", row["original_language"])
	if names := classicPageNames(row["networks"]); len(names) > 0 {
		add("电视网", names)
	}
	add("出品国家", strings.Join(classicPageNames(row["production_countries"]), ", "))
	add("制作公司", strings.Join(classicPageNames(row["production_companies"]), ", "))
	return facts
}

func classicPageNames(raw any) []string {
	names := []string{}
	for _, v := range slice(raw) {
		if name := text(objectValue(v)["name"]); name != "" {
			names = append(names, name)
		}
	}
	return names
}

func (api mediaTitleCatalog) classicDetailPage(ctx context.Context, m *classicKeywordMedia) (map[string]any, error) {
	row := m.TMDB
	id, kind := text(row["id"]), text(row["media_type"])
	client, err := openTMDBPeople(api.service.configStore, api.service.client.Transport)
	if err != nil {
		return nil, err
	}
	defer client.close()
	seasons, sel, err := classicIndexedRows(row, "seasons", client.imageBase)
	if err != nil {
		return nil, err
	}
	q := searchresults.MediaQuery{Movie: kind == "movie", Title: text(m.Title), Year: text(m.Year), ID: id}
	state, ids, err := searchresults.PageMediaState(ctx, api.categories.configPath, q, true, sel)
	if err != nil {
		return nil, err
	}
	setMediaPageStates(seasons, ids)
	var playback any
	if state.ItemID != nil {
		mc, server, settings, e := configuredMediaClient(client.settings, api.service.client.Transport)
		if e == nil {
			live, e := mc.Inventory(ctx, text(settings["username"]), mediaserver.Identity{Title: q.Title, Year: q.Year, TMDBID: id, TV: !q.Movie})
			if e == nil && slices.Contains(live.ItemIDs, *state.ItemID) {
				link, e := mc.PlaybackURL(ctx, *state.ItemID, text(objectValue(client.settings[server])["play_host"]))
				if e == nil {
					playback = link
				}
			}
		}
	}
	background := []string{}
	addImage := func(v any) {
		path := text(v)
		if tmdbImageURL(client.imageBase, path) != "" {
			background = append(background, client.imageBase+"/t/p/original"+path)
		}
	}
	for _, v := range slice(objectValue(row["images"])["backdrops"]) {
		addImage(objectValue(v)["file_path"])
	}
	addImage(row["backdrop_path"])
	crew := []map[string]any{}
	credits := objectValue(row["credits"])
	for _, v := range slice(credits["crew"]) {
		p := objectValue(v)
		crew = append(crew, map[string]any{text(p["name"]): p["job"]})
		if len(crew) == 6 {
			break
		}
	}
	code := "TV"
	minutes := int(number(row["runtime"]))
	if kind == "movie" {
		code = "MOV"
	} else if times := slice(row["episode_run_time"]); len(times) > 0 {
		minutes = int(number(times[0]))
	}
	runtime := ""
	if minutes >= 60 {
		runtime = fmt.Sprintf("%d小时%d分", minutes/60, minutes%60)
	} else if minutes > 0 {
		runtime = fmt.Sprintf("%d分钟", minutes)
	}
	cast := []personListingRow{}
	if raw, ok := credits["cast"].([]any); ok {
		data, err := json.Marshal(raw)
		if err != nil {
			return nil, err
		}
		var entries []map[string]json.RawMessage
		if err = json.Unmarshal(data, &entries); err != nil {
			return nil, err
		}
		cast = client.castRows(entries)
	} else {
		cast, err = client.cast(ctx, id, code)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			cast = []personListingRow{}
		}
	}
	var doubanID any
	doubanLink := ""
	if m.DoubanID != "" {
		doubanID = m.DoubanID
		doubanLink = classicDetailURL(kind, "DB:"+m.DoubanID)
	}
	vote, _ := strconv.ParseFloat(strconv.FormatFloat(number(row["vote_average"]), 'f', 1, 64), 64)
	return map[string]any{"code": 0, "data": map[string]any{
		"tmdbid": row["id"], "title": m.Title, "year": m.Year, "douban_id": doubanID, "douban_link": doubanLink, "background": background,
		"image": api.classicPoster(ctx, client.settings, row, kind), "vote": vote, "genres": strings.Join(classicPageNames(row["genres"]), ", "),
		"overview": row["overview"], "runtime": runtime, "fact": classicPageFacts(row, kind, vote), "crews": crew, "actors": cast,
		"link": classicDetailURL(kind, id), "fav": state.Favorite, "rssid": state.Subscription, "item_url": playback, "seasons": seasons,
	}}, nil
}

func (api mediaTitleCatalog) readMediaPage(ctx context.Context, op string, in io.Reader) (map[string]any, error) {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return mediaPageFailure("媒体查询参数无效"), nil
	}
	return api.mediaPage(ctx, op, fields)
}

func (api mediaTitleCatalog) mediaPageHandler(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !api.authorize(w, r) {
			return
		}
		result, err := api.readMediaPage(r.Context(), op, r.Body)
		if err != nil {
			writeAPIError(w, 502, 502, "媒体查询暂不可用")
			return
		}
		writeJSON(w, 200, result)
	}
}

func mediaPageCommand(ctx context.Context, path, op string, in io.Reader, out io.Writer) error {
	return withMediaCatalog(path, func(api mediaTitleCatalog) error {
		result, err := api.readMediaPage(ctx, op, in)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(result)
	})
}
