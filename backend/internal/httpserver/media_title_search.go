package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/douban"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
	"github.com/0xforee/nas-tools/backend/internal/scraper"
	"github.com/0xforee/nas-tools/backend/internal/searchresults"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
	"github.com/0xforee/nas-tools/backend/internal/wordconfig"
	"gopkg.in/yaml.v3"
)

var errCatalogQuery = errors.New("invalid title query")

type mediaTitleCatalog struct {
	mediaDetailAPI
	categories mediaCategoryAPI
}
type catalogQuery struct {
	Keyword string `json:"keyword"`
	Source  string `json:"searchtype"`
	Page    int    `json:"page"`
}
type catalogCandidate struct {
	row, tmdb      map[string]any
	episodes       mediameta.EpisodeInfo
	artKind, artID string
}

func (c catalogCandidate) chatChoice() map[string]any {
	r := c.row
	return map[string]any{"title": r["title"], "year": r["year"], "tmdb_id": r["tmdb_id"], "douban_id": r["douban_id"], "overview": r["overview"], "poster_path": r["image"], "vote_average": r["vote"],
		"begin_season": c.episodes.Season, "end_season": c.episodes.EndSeason, "begin_episode": c.episodes.Episode, "end_episode": c.episodes.EndEpisode, "rss_sites": r["rss_sites"], "search_sites": r["search_sites"], "download_setting": r["download_setting"],
		"original": r["org_string"], "kind": r["type"], "tmdb": c.tmdb}
}

func setCatalogType(row map[string]any, label string, ep mediameta.EpisodeInfo) {
	row["type"], row["media_type"] = label, label
	seasons := brushEpisodeList(ep.Season, ep.EndSeason)
	if len(seasons) == 0 && ep.Season == nil && label != "电影" {
		seasons = []int{1}
	}
	row["season"], row["episode"] = seasons, brushEpisodeList(ep.Episode, ep.EndEpisode)
}

func (api mediaTitleCatalog) search(ctx context.Context, q catalogQuery, chat bool) ([]map[string]any, error) {
	rows := []map[string]any{}
	if q.Page == 0 {
		q.Page = 1
	}
	if q.Page < 1 || q.Page > 500 || len(q.Keyword) > 64<<10 {
		return nil, errCatalogQuery
	}
	key, err := mediameta.ParseSearchKeyword(q.Keyword)
	if err != nil {
		return nil, errCatalogQuery
	}
	if key.Content == "" {
		return rows, nil
	}
	if api.service.words == nil || api.service.systemConfig == nil {
		return nil, errors.New("title settings unavailable")
	}
	_, words, err := api.service.words.List(ctx)
	if err != nil {
		return nil, err
	}
	options, err := mediameta.ReadLabelOptions(ctx, api.service.systemConfig)
	if err != nil {
		return nil, err
	}
	snapshot, err := api.service.configStore.Snapshot()
	if err != nil {
		return nil, err
	}
	local := func(s string) (map[string]any, mediameta.EpisodeInfo, error) {
		processed, err := wordconfig.ProcessWords(ctx, s, words)
		if err != nil {
			return nil, mediameta.EpisodeInfo{}, err
		}
		meta, err := mediameta.ParseCatalogTitle(ctx, processed.Title, options)
		if err != nil {
			return nil, mediameta.EpisodeInfo{}, err
		}
		r, ep := classicLocalTitle(s, processed, meta)
		return r, ep, nil
	}
	kind := ""
	if key.TV {
		kind = "tv"
	}
	var items []catalogCandidate
	if q.Source == "douban" || q.Source != "tmdb" && truthy(objectValue(snapshot["laboratory"])["use_douban_titles"]) {
		if key.Title == "" {
			return rows, nil
		}
		choices, err := (douban.Client{Transport: api.service.client.Transport}).TitleChoices(ctx, key.Title, kind, q.Page)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return rows, nil
		} // Classic Douban picker treats an unavailable catalog as empty.
		for _, v := range choices {
			r, ep, err := local(v.Title)
			if err != nil {
				return nil, err
			}
			if key.Season != nil && *key.Season > 1 && (ep.Season == nil || *ep.Season != *key.Season) {
				continue
			}
			label := "电影"
			if v.Kind == "tv" {
				label = "电视剧"
			}
			title := v.Title
			if key.Episode != nil && *key.Episode != 0 {
				ep.Episode = key.Episode
				title += " 第" + strconv.Itoa(*key.Episode) + "集"
			}
			setCatalogType(r, label, ep)
			id := douban.ID(v.ID)
			r["id"], r["orgid"], r["tmdb_id"], r["douban_id"] = "DB:"+id, "DB:"+id, "DB:"+id, catalogScalar(v.ID)
			r["title"], r["year"], r["vote"], r["image"], r["poster"] = title, catalogScalar(v.Year), catalogScalar(v.Vote), v.Image, v.Image
			r["overview"], r["link"] = strings.TrimSpace(v.Overview), "https://movie.douban.com/subject/"+id
			items = append(items, catalogCandidate{row: r, episodes: ep})
		}
	} else {
		if strings.TrimSpace(text(objectValue(snapshot["app"])["rmt_tmdbkey"])) == "" {
			return rows, nil
		}
		lookup, lookupEp, err := local(key.Content)
		if err != nil {
			return nil, err
		}
		title := classicLookupName(lookup)
		if title == "" {
			return rows, nil
		}
		client, err := openTMDBPeople(api.service.configStore, api.service.client.Transport)
		if err != nil {
			return nil, err
		}
		defer client.close()
		hits, err := searchTMDBTitles(ctx, &http.Client{Transport: client.transport}, snapshot, titleQuery{Title: title, Kind: kind, Year: text(lookup["year"]), Page: q.Page})
		if err != nil {
			return nil, err
		}
		if len(hits) == 0 {
			return rows, nil
		}
		base, ep := lookup, lookupEp
		if q.Keyword != key.Content {
			base, ep, err = local(q.Keyword)
			if err != nil {
				return nil, err
			}
		}
		categories, err := api.categories.load()
		if err != nil {
			return nil, err
		}
		for _, v := range hits {
			if lookupEp.TV && v.Kind == "movie" {
				continue
			}
			candidate, err := catalogTMDBCandidate(v, base, ep, lookupEp, client.imageBase, categories)
			if err != nil {
				return nil, err
			}
			items = append(items, candidate)
		}
		if !chat {
			catalogArtwork(ctx, client.transport, items)
		}
	}
	for _, v := range items {
		if chat {
			rows = append(rows, v.chatChoice())
		} else {
			rows = append(rows, v.row)
		}
	}
	return rows, nil
}

// The mobile catalog can return its IDs, ratings and years as strings or numbers.
func catalogScalar(raw json.RawMessage) any {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return nil
	}
	return value
}

func classicLookupName(fields map[string]any) string {
	title := text(fields["cn_name"])
	if (title == "" || strings.ContainsFunc(title, func(r rune) bool { return r != ' ' && (r < '一' || r > '鿿') })) && text(fields["en_name"]) != "" {
		title = text(fields["en_name"])
	}
	return title
}

func catalogTMDBCandidate(v tmdbTitleChoice, base map[string]any, ep, query mediameta.EpisodeInfo, imageBase string, categories yaml.Node) (catalogCandidate, error) {
	var info map[string]any
	dec := json.NewDecoder(bytes.NewReader(v.Info))
	dec.UseNumber()
	if err := dec.Decode(&info); err != nil {
		return catalogCandidate{}, err
	}
	row := maps.Clone(base)
	result := catalogCandidate{row: row, tmdb: info, episodes: ep, artKind: v.Kind}
	id := text(info["id"])
	row["id"], row["orgid"], row["tmdb_id"] = info["id"], info["id"], info["id"]
	row["original_language"], row["overview"] = info["original_language"], strings.TrimSpace(text(info["overview"]))
	vote, _ := strconv.ParseFloat(strconv.FormatFloat(number(info["vote_average"]), 'f', 1, 64), 64)
	row["vote"] = vote
	networks := []any{}
	for _, network := range slice(info["networks"]) {
		networks = append(networks, objectValue(network)["name"])
	}
	row["networks"] = networks
	ext := objectValue(info["external_ids"])
	if len(ext) > 0 {
		row["imdb_id"] = text(ext["imdb_id"])
	}
	categoryKind, label := v.Kind, "电影"
	if v.Kind == "movie" {
		row["title"], row["original_title"], row["release_date"], row["runtime"] = info["title"], info["original_title"], info["release_date"], info["runtime"]
		result.artID = id
		info["media_type"] = "电影"
	} else {
		label = "电视剧"
		info["media_type"] = label
		for _, genre := range slice(info["genre_ids"]) {
			if text(genre) == "16" {
				categoryKind, label = "anime", "动漫"
				break
			}
		}
		row["title"], row["original_title"], row["release_date"], row["runtime"] = info["name"], info["original_name"], info["first_air_date"], nil
		if times := slice(info["episode_run_time"]); len(times) > 0 {
			row["runtime"] = times[0]
		}
		result.artID = text(ext["tvdb_id"])
	}
	setCatalogType(row, label, ep)
	category, err := matchMediaCategory(categories, categoryKind, info)
	if err != nil {
		return catalogCandidate{}, err
	}
	row["category"] = category
	if date := text(row["release_date"]); date != "" {
		row["year"] = date[:min(len(date), 4)]
	}
	row["link"] = "https://www.themoviedb.org/" + v.Kind + "/" + id
	if ep.Season != nil && *ep.Season != 0 && query.Season != nil {
		row["title"] = text(row["title"]) + " 第" + mediameta.ChineseSeasonNumber(*query.Season) + "季"
	}
	if ep.Episode != nil && *ep.Episode != 0 && query.Episode != nil {
		row["title"] = text(row["title"]) + " 第" + strconv.Itoa(*query.Episode) + "集"
	}
	row["image"] = tmdbImageURL(imageBase, text(info["poster_path"]))
	row["poster"] = row["image"]
	if backdrop := tmdbImageURL(imageBase, text(info["backdrop_path"])); backdrop != "" {
		row["backdrop"] = backdrop
	}
	return result, nil
}

// Share a lookup among duplicate hits. A slow artwork provider must not hold up a whole page.
func catalogArtwork(ctx context.Context, transport http.RoundTripper, items []catalogCandidate) {
	type identity struct{ kind, id string }
	groups := map[identity][]map[string]any{}
	for _, item := range items {
		if numericTMDBID(item.artID) {
			k := identity{item.artKind, item.artID}
			groups[k] = append(groups[k], item.row)
		}
	}
	var workers sync.WaitGroup
	jobs := make(chan identity, len(groups))
	for k := range groups {
		jobs <- k
	}
	close(jobs)
	for range min(4, len(groups)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for k := range jobs {
				if ctx.Err() != nil {
					return
				}
				lookup, cancel := context.WithTimeout(ctx, 5*time.Second)
				catalog, err := (scraper.Client{Transport: transport}).Fanart(lookup, k.kind, k.id)
				cancel()
				if err != nil {
					continue
				}
				for _, r := range groups[k] {
					if thumb := catalog.Images["thumb"]; thumb != "" {
						r["backdrop"] = thumb
					}
					if text(r["poster"]) == "" {
						r["poster"] = catalog.Images["poster"]
					}
				}
			}
		}()
	}
	workers.Wait()
}

func mediaCatalogCommand(ctx context.Context, path string, chat bool, in io.Reader, out io.Writer) error {
	var q catalogQuery
	input := &io.LimitedReader{R: in, N: 256 << 10}
	d := json.NewDecoder(input)
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || input.N == 0 {
		return errors.New("invalid catalog query")
	}
	return withMediaCatalog(path, func(api mediaTitleCatalog) error {
		rows, err := api.search(ctx, q, chat)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(rows)
	})
}

func withMediaCatalog(path string, run func(mediaTitleCatalog) error) error {
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	db := (config.Application{Path: path}).UserDatabasePath()
	words, err := wordconfig.Open(db)
	if err != nil {
		return err
	}
	defer words.Close()
	settings, err := systemconfig.Open(db)
	if err != nil {
		return err
	}
	defer settings.Close()
	store := config.NewStore(path)
	api := mediaTitleCatalog{mediaDetailAPI: mediaDetailAPI{service: subscriptionService{databasePath: db, words: words, systemConfig: settings, configStore: store, client: &http.Client{}}}, categories: mediaCategoryAPI{config: store, configPath: path, defaultPath: os.Getenv("NASTOOL_DEFAULT_CATEGORY")}}
	return run(api)
}

func (api mediaTitleCatalog) serve(w http.ResponseWriter, r *http.Request) {
	if !api.authorize(w, r) {
		return
	}
	var q catalogQuery
	command := r.URL.Path == "/do"
	if r.Method == http.MethodGet {
		params := r.URL.Query()
		q.Keyword, q.Source = params.Get("keyword"), params.Get("source")
		page, err := personCreditsPageNumber(params.Get("page"))
		if q.Keyword == "" || page < 1 || page > 500 || err != nil || q.Source != "" && q.Source != "tmdb" && q.Source != "douban" {
			writeAPIError(w, 400, 400, "影视搜索条件无效")
			return
		}
		q.Page = page
	} else if command {
		fields, err := decodeBrushFields(r.Body)
		if err != nil {
			writeAPIError(w, 400, 400, "影视搜索参数无效")
			return
		}
		q.Keyword, q.Source = text(fields["keyword"]), text(fields["searchtype"])
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		if r.ParseForm() != nil || !r.PostForm.Has("keyword") {
			writeAPIError(w, 400, 400, "缺少搜索关键词")
			return
		}
		q.Keyword = r.PostForm.Get("keyword")
	}
	if q.Keyword == "" {
		if command {
			writeJSON(w, 200, []any{})
		} else {
			writeJSON(w, 200, map[string]any{"code": -1, "success": false, "message": "服务异常，未获取到返回结果"})
		}
		return
	}
	rows, err := api.search(r.Context(), q, false)
	if err != nil {
		if errors.Is(err, errCatalogQuery) {
			writeAPIError(w, 400, 400, "影视搜索条件无效")
			return
		}
		writeAPIError(w, 502, 502, "影视词条查询失败")
		return
	}
	if r.Method == http.MethodGet && len(rows) > 0 {
		queries := make([]searchresults.MediaQuery, len(rows))
		for i, row := range rows {
			queries[i] = searchresults.MediaQuery{Movie: row["type"] == "电影", Title: text(row["title"]), Year: text(row["year"]), ID: text(row["id"])}
		}
		states, err := searchresults.MediaStates(r.Context(), api.categories.configPath, queries)
		if err != nil {
			writeAPIError(w, 503, 503, "订阅或媒体库状态暂不可用")
			return
		}
		for i, st := range states {
			rows[i]["fav"], rows[i]["rssid"] = st.Favorite, st.Subscription
		}
	}
	if command {
		writeJSON(w, 200, map[string]any{"code": 0, "result": rows})
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "message": "", "data": map[string]any{"result": rows}})
}
