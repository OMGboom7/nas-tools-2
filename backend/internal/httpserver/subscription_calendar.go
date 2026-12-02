package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/0xforee/nas-tools/backend/internal/douban"
)

const (
	movieDates     = "movie_calendar_data"
	tvDates        = "tv_calendar_data"
	movieSources   = "get_movie_rss_items"
	tvSources      = "get_tv_rss_items"
	calendarEvents = "get_ical_events"
	subDetail      = "rss_detail"
)

type calendarRecord = map[string]any

func calendarCommand(cmd string) bool {
	switch cmd {
	case movieDates, tvDates, movieSources, tvSources, calendarEvents, subDetail:
		return true
	}
	return false
}
func calendarFailure(message string) calendarRecord {
	return calendarRecord{"code": 1, "retmsg": message}
}
func (s subscriptionService) calendarDates(ctx context.Context, cmd string, in calendarRecord) calendarRecord {
	id := text(in["id"])
	if id == "" {
		return calendarFailure("没有TMDBID信息")
	}
	kind, label := "movie", "电影"
	if cmd == tvDates {
		kind, label = "tv", "电视剧"
	}
	var title, poster, date string
	var vote any
	makeEvent := func() calendarRecord {
		year := date
		if len(year) > 4 {
			year = year[:4]
		}
		return calendarRecord{"type": label, "title": title, "start": date, "id": id, "year": year, "poster": poster, "vote_average": vote, "rssid": in["rssid"]}
	}
	var transport http.RoundTripper
	if s.client != nil {
		transport = s.client.Transport
	}
	if strings.HasPrefix(id, "DB:") {
		raw, err := (douban.Client{Transport: transport}).SubjectDocument(ctx, kind, strings.TrimPrefix(id, "DB:"))
		var doc struct {
			Title  string
			Cover  string   `json:"cover_url"`
			Dates  []string `json:"pubdate"`
			Rating struct{ Value any }
		}
		if err != nil || json.Unmarshal(raw, &doc) != nil {
			return calendarFailure("无法查询到豆瓣信息")
		}
		title, poster, vote = doc.Title, doc.Cover, doc.Rating.Value
		if len(doc.Dates) > 0 {
			date = doc.Dates[0]
			if first, last := strings.IndexByte(date, '('), strings.LastIndexByte(date, ')'); first >= 0 && last >= first {
				date = strings.TrimSpace(date[:first] + date[last+1:])
			}
		}
		if vote == nil || text(vote) == "" || text(vote) == "0" {
			vote = "无"
		}
	} else {
		if !numericTMDBID(id) || s.configStore == nil {
			return calendarFailure("无法查询到TMDB信息")
		}
		settings, err := s.configStore.Snapshot()
		if err != nil {
			return calendarFailure("无法查询到TMDB信息")
		}
		app := objectValue(settings["app"])
		imageBase := strings.TrimRight(defaultString(text(app["tmdb_image_url"]), "https://image.tmdb.org"), "/")
		if proxies := objectValue(app["proxies"]); text(proxies["https"]) != "" {
			transport, err = siteProxyTransport(transport, proxies, "https")
			if err != nil {
				return calendarFailure("无法查询到TMDB信息")
			}
			defer (&http.Client{Transport: transport}).CloseIdleConnections()
		}
		q := tmdbDetailQuery{Kind: kind, ID: id, Localize: true}
		season := 0
		if kind == "tv" {
			season, err = strconv.Atoi(text(in["season"]))
			if err != nil || season < 0 {
				return calendarFailure("季号不正确")
			}
			q.Season = &season
		}
		doc, err := fullTMDBDetail(ctx, settings, transport, q)
		if err != nil {
			return calendarFailure("无法查询到TMDB信息")
		}
		poster = tmdbImageURL(imageBase, text(doc["poster_path"]))
		if kind == "tv" {
			if poster == "" {
				q.Season = nil
				if show, e := fullTMDBDetail(ctx, settings, transport, q); e == nil {
					poster = tmdbImageURL(imageBase, text(show["poster_path"]))
				}
			}
			episodes, ok := doc["episodes"].([]any)
			if !ok {
				return calendarFailure("无法查询到TMDB信息")
			}
			events := make([]calendarRecord, 0, len(episodes))
			label = "剧集"
			date = text(doc["air_date"])
			name := text(in["name"])
			if name == "" {
				name = text(doc["name"])
			}
			for _, raw := range episodes {
				ep := objectValue(raw)
				number := text(ep["episode_number"])
				if number == "" {
					continue
				}
				title = fmt.Sprintf("%s 第%d季第%s集", name, season, number)
				if season == 1 {
					title = fmt.Sprintf("%s 第%s集", name, number)
				}
				vote = ep["vote_average"]
				if f, e := strconv.ParseFloat(text(vote), 64); e != nil || f == 0 {
					vote = "无"
				}
				event := makeEvent()
				event["start"] = ep["air_date"]
				events = append(events, event)
			}
			return calendarRecord{"code": 0, "events": events}
		}
		title, date, vote = text(doc["title"]), text(doc["release_date"]), doc["vote_average"]
	}
	if date == "" {
		return calendarFailure("上映日期不正确")
	}
	event := makeEvent()
	if kind == "tv" {
		return calendarRecord{"code": 0, "events": []calendarRecord{event}}
	}
	event["code"] = 0
	return event
}

func (s subscriptionService) calendarSources(ctx context.Context, tv bool) ([]calendarRecord, error) {
	db, err := s.openNativeSubscriptionDatabase(ctx)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	table := "RSS_MOVIES"
	if tv {
		table = "RSS_TVS"
	}
	rows, err := querySubscriptionRows(ctx, tx, table, " ORDER BY ID")
	if err != nil {
		return nil, err
	}
	result := []calendarRecord{}
	seen := map[string]bool{}
	appendTV := func(item calendarRecord) {
		id := text(item["id"])
		season, err := strconv.Atoi(strings.TrimPrefix(strings.ToUpper(text(item["season"])), "S"))
		if id == "" || err != nil || season < 0 {
			return
		}
		key := id + "_" + strconv.Itoa(season)
		if seen[key] {
			return
		}
		seen[key] = true
		entry := calendarRecord{"id": item["id"], "season": season, "name": item["name"]}
		if v, ok := item["rssid"]; ok {
			entry["rssid"] = v
		}
		result = append(result, entry)
	}
	for _, row := range rows {
		if text(row["TMDBID"]) == "" {
			continue
		}
		item := calendarRecord{"id": row["TMDBID"], "rssid": row["ID"]}
		if tv {
			item["name"] = row["NAME"]
			item["season"] = row["SEASON"]
			appendTV(item)
		} else {
			result = append(result, item)
		}
	}
	if tv {
		rows, err := tx.QueryContext(ctx, "SELECT MEDIAINFOS FROM CONFIG_USER_RSS WHERE MEDIAINFOS IS NOT NULL AND MEDIAINFOS<>'' ORDER BY STATE DESC,ID")
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var data string
			if err := rows.Scan(&data); err != nil {
				return nil, err
			}
			var items []calendarRecord
			d := json.NewDecoder(strings.NewReader(data))
			d.UseNumber()
			if err := d.Decode(&items); err != nil {
				return nil, err
			}
			for _, item := range items {
				appendTV(item)
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return result, tx.Commit()
}

func (s subscriptionService) calendarDetail(ctx context.Context, in calendarRecord) (calendarRecord, error) {
	kind := text(in["rsstype"])
	if kind == "" {
		kind = text(in["type"])
	}
	table := "RSS_MOVIES"
	switch kind {
	case "MOV", "电影":
		kind = "MOV"
	case "TV", "电视剧", "动漫":
		kind = "TV"
		table = "RSS_TVS"
	default:
		return calendarRecord{"code": 1}, nil
	}
	id, err := strconv.ParseInt(text(in["rssid"]), 10, 64)
	if err != nil || id <= 0 {
		return calendarRecord{"code": 1}, nil
	}
	db, err := s.openNativeSubscriptionDatabase(ctx)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	row, err := readNativeSubscriptionRow(ctx, db, table, id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return calendarRecord{"code": 1}, nil
	}
	item := normalizeNativeSubscriptionRow(row)
	detail := calendarRecord{"type": kind}
	for _, k := range strings.Fields("id name year tmdbid image over_edition filter_restype filter_pix filter_team filter_rule filter_include filter_exclude save_path download_setting fuzzy_match state keyword") {
		detail[k] = item[k]
	}
	detail["overview"] = row["DESC"]
	if kind == "MOV" {
		detail["filter_include"], detail["filter_exclude"] = row["FILTER_INCLUDE"], row["FILTER_EXCLUDE"]
	}
	detail["over_edition"] = truthy(item["over_edition"])
	detail["fuzzy_match"] = truthy(item["fuzzy_match"])
	var note calendarRecord
	if raw := text(row["NOTE"]); raw != "" {
		if err := json.Unmarshal([]byte(raw), &note); err != nil {
			return nil, err
		}
	}
	for _, k := range []string{"poster", "vote", "release_date"} {
		detail[k] = note[k]
	}
	if kind == "TV" {
		for _, k := range strings.Fields("total lack total_ep current_ep season") {
			detail[k] = item[k]
		}
	}
	for _, k := range []string{"rss_sites", "search_sites"} {
		selected := stringsOf(item[k])
		allowed := map[string]bool{}
		names := []string{}
		if len(selected) > 0 {
			var values any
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
			for _, opt := range normalizeNamedOptions(values) {
				allowed[opt.Label] = true
			}
			for _, name := range selected {
				if allowed[name] {
					names = append(names, name)
				}
			}
		}
		detail[k] = names
	}
	return calendarRecord{"code": 0, "detail": detail}, nil
}

func (s subscriptionService) calendarAction(ctx context.Context, cmd string, in calendarRecord) (calendarRecord, error) {
	switch cmd {
	case movieDates, tvDates:
		return s.calendarDates(ctx, cmd, in), nil
	case subDetail:
		return s.calendarDetail(ctx, in)
	case movieSources, tvSources:
		items, err := s.calendarSources(ctx, cmd == tvSources)
		return calendarRecord{"code": 0, "result": items}, err
	case calendarEvents:
		events := []calendarRecord{}
		missing := 0
		for _, kind := range []string{movieDates, tvDates} {
			items, err := s.calendarSources(ctx, kind == tvDates)
			if err != nil {
				return nil, err
			}
			// Bound simultaneous provider requests and keep the stored subscription order.
			replies := make([]calendarRecord, len(items))
			indices := make(chan int)
			var workers sync.WaitGroup
			for range min(4, len(items)) {
				workers.Add(1)
				go func() {
					defer workers.Done()
					for i := range indices {
						if ctx.Err() == nil {
							replies[i] = s.calendarDates(ctx, kind, items[i])
						}
					}
				}()
			}
			for i := range items {
				if ctx.Err() != nil {
					break
				}
				indices <- i
			}
			close(indices)
			workers.Wait()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			for _, reply := range replies {
				if reply["code"] != 0 {
					missing++
					continue
				}
				if kind == movieDates {
					events = append(events, reply)
				} else {
					events = append(events, reply["events"].([]calendarRecord)...)
				}
			}
		}
		return calendarRecord{"code": 0, "result": events, "unavailable": missing}, ctx.Err()
	}
	return nil, errors.New("unknown calendar operation")
}
