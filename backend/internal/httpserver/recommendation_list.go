package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/douban"
	"github.com/0xforee/nas-tools/backend/internal/downloadhistory"
	"github.com/0xforee/nas-tools/backend/internal/searchresults"
)

func optionalValue[T any](v *T) any {
	if v == nil {
		return nil
	}
	return *v
}
func (c personCredit) fields() map[string]any {
	id := optionalValue(c.ID)
	return map[string]any{"id": id, "orgid": id, "tmdbid": id, "title": optionalValue(c.Title), "type": c.Type, "media_type": c.MediaType, "year": c.Year, "vote": c.Vote, "image": c.Image, "overview": optionalValue(c.Overview)}
}

func (api mediaTitleCatalog) tmdbList(ctx context.Context, path, kind string, page int, filters map[string]any, needPoster bool) ([]map[string]any, error) {
	client, err := openTMDBPeople(api.service.configStore, api.service.client.Transport)
	if err != nil {
		return nil, err
	}
	defer client.close()
	rows := []map[string]any{}
	if text(objectValue(client.settings["app"])["rmt_tmdbkey"]) == "" {
		return rows, nil
	}
	params := map[string]string{}
	for k, v := range filters {
		if k != "api_key" && k != "language" {
			params[k] = text(v)
		}
	}
	params["page"] = strconv.Itoa(page)
	var data struct{ Results []tmdbCard }
	if err := client.read(ctx, path, "", params, 8<<20, &data); err != nil {
		return nil, err
	}
	if data.Results == nil {
		return nil, errors.New("invalid TMDB list")
	}
	for _, entry := range data.Results {
		card, err := entry.credit(kind == "movie" || kind == "" && entry.Type == "movie", client.imageBase)
		if err != nil {
			return nil, err
		}
		if !needPoster || card.Image != "" {
			rows = append(rows, card.fields())
		}
	}
	return rows, nil
}

func (api mediaTitleCatalog) downloadedList(ctx context.Context, page int) ([]map[string]any, error) {
	db, err := api.service.openNativeSubscriptionDatabase(ctx)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	items, err := downloadhistory.Page(ctx, db, page)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(items))
	for _, r := range items {
		kind := "TV"
		if r["TYPE"] == "电影" {
			kind = "MOV"
		}
		rows = append(rows, map[string]any{"id": r["TMDBID"], "orgid": r["TMDBID"], "tmdbid": r["TMDBID"], "title": r["TITLE"], "type": kind, "media_type": r["TYPE"], "year": r["YEAR"], "vote": r["VOTE"], "image": r["POSTER"], "overview": r["TORRENT"], "date": r["DATE"], "site": r["SITE"]})
	}
	return rows, nil
}

func (api mediaTitleCatalog) recommendationItems(ctx context.Context, f map[string]any, page int) ([]map[string]any, error) {
	typ, sub := text(f["type"]), text(f["subtype"])
	params := objectValue(f["params"])
	kind := "tv"
	if sub == "MOV" || sub == "电影" {
		kind = "movie"
	}
	db := douban.Client{Transport: api.service.client.Transport}
	switch typ {
	case "SEARCH":
		return api.search(ctx, catalogQuery{Keyword: text(f["keyword"]), Source: text(f["source"]), Page: page}, false)
	case "DOWNLOADED":
		return api.downloadedList(ctx, page)
	case "TRENDING":
		return api.tmdbList(ctx, discoveryCategories["trending"], "", page, nil, false)
	case "DISCOVER":
		return api.tmdbList(ctx, "/discover/"+kind, kind, page, params, true)
	case "DOUBANTAG":
		return db.Discovery(ctx, "", kind, text(params["sort"]), text(params["tags"]), page)
	case "MOV", "TV", "ALL":
		if category := map[string]string{"hm": "popular-movies", "ht": "popular-series", "nm": "new-movies", "nt": "new-series"}[sub]; category != "" {
			path := discoveryCategories[category]
			return api.tmdbList(ctx, path, strings.Split(path, "/")[1], page, nil, false)
		}
		if douban.IsCollection(sub) {
			return db.Discovery(ctx, sub, "", "", "", page)
		}
		switch sub {
		case "sim", "more":
			id := text(f["tmdbid"])
			if id == "" {
				return nil, nil
			}
			if !numericTMDBID(id) {
				return nil, errCatalogQuery
			}
			kind = "tv"
			if typ == "MOV" {
				kind = "movie"
			}
			relation := "similar"
			if sub == "more" {
				relation = "recommendations"
			}
			return api.tmdbList(ctx, "/"+kind+"/"+id+"/"+relation, kind, page, nil, false)
		case "person":
			id := text(f["personid"])
			if id == "" {
				return nil, nil
			}
			if typ == "ALL" {
				typ = ""
			}
			credits, err := personCredits(ctx, api.service.configStore, api.service.client.Transport, id, typ, page)
			if err != nil {
				return nil, err
			}
			rows := make([]map[string]any, 0, len(credits.Items))
			for _, r := range credits.Items {
				rows = append(rows, r.fields())
			}
			return rows, nil
		case "bangumi":
			return api.calendarList(ctx, page, text(f["week"]))
		}
	}
	return []map[string]any{}, nil
}

func (api mediaTitleCatalog) recommendationList(ctx context.Context, f map[string]any) ([]map[string]any, error) {
	page, err := personCreditsPageNumber(text(f["page"]))
	if page == 0 {
		page = 1
	}
	if err != nil || page > int(^uint(0)>>1)/30 || page < -int(^uint(0)>>1)/30 {
		return nil, errCatalogQuery
	}
	rows, err := api.recommendationItems(ctx, f, page)
	if err != nil || len(rows) == 0 {
		return rows, err
	}
	if err := api.markCatalogRows(ctx, rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func (api mediaTitleCatalog) markCatalogRows(ctx context.Context, rows []map[string]any) error {
	queries := make([]searchresults.MediaQuery, len(rows))
	for i, r := range rows {
		queries[i] = searchresults.MediaQuery{Movie: r["type"] == "电影" || r["type"] == "MOV", Title: text(r["title"]), Year: text(r["year"]), ID: text(r["id"])}
	}
	states, err := searchresults.MediaStates(ctx, api.categories.configPath, queries)
	if err != nil {
		return err
	}
	for i, s := range states {
		rows[i]["fav"], rows[i]["rssid"] = s.Favorite, s.Subscription
	}
	return nil
}

func (api mediaTitleCatalog) serveRecommendationList(w http.ResponseWriter, r *http.Request) {
	if !api.authorize(w, r) {
		return
	}
	command := r.URL.Path != "/api/v1/recommend/list"
	var f map[string]any
	var err error
	if command {
		f, err = decodeBrushFields(r.Body)
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		err = r.ParseForm()
		f = map[string]any{}
		for _, k := range []string{"type", "subtype", "page", "keyword", "source", "tmdbid", "personid", "week"} {
			f[k] = r.PostForm.Get(k)
		}
		if !r.PostForm.Has("type") || !r.PostForm.Has("subtype") || r.PostForm.Get("page") == "" {
			err = errCatalogQuery
		}
		if raw := r.PostForm.Get("params"); raw != "" && err == nil {
			var params map[string]any
			err = json.Unmarshal([]byte(raw), &params)
			f["params"] = params
		}
	}
	if err != nil {
		writeAPIError(w, 400, 400, "推荐列表参数无效")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	rows, err := api.recommendationList(ctx, f)
	if err != nil {
		if errors.Is(err, errCatalogQuery) {
			writeAPIError(w, 400, 400, "推荐列表参数无效")
		} else {
			writeAPIError(w, 502, 502, "推荐列表暂不可用")
		}
		return
	}
	if command {
		writeJSON(w, 200, map[string]any{"code": 0, "Items": rows})
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "message": "", "data": map[string]any{"Items": rows}})
}

func recommendationCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	f, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	return withMediaCatalog(path, func(api mediaTitleCatalog) error {
		rows, err := api.recommendationList(ctx, f)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(rows)
	})
}

func (api mediaTitleCatalog) calendarList(ctx context.Context, page int, week string) ([]map[string]any, error) {
	wanted := 0
	if week != "" {
		n, err := strconv.Atoi(week)
		if err != nil {
			return nil, errCatalogQuery
		}
		wanted = n
	}
	endpoint := url.URL{Scheme: "https", Host: "api.bgm.tv", Path: "/calendar", RawQuery: url.Values{"_ts": {time.Now().Format("20060102")}}.Encode()}
	raw, err := api.service.bangumiDocument(ctx, endpoint, 8<<20)
	if err != nil {
		return nil, err
	}
	var days []struct {
		Weekday struct {
			ID int
			CN string
		}
		Items []struct {
			ID                 json.Number
			Name, Summary, URL *string
			NameCN             string `json:"name_cn"`
			Air                string `json:"air_date"`
			Rating             *struct{ Score json.RawMessage }
			Images             *struct{ Large *string }
		}
	}
	if err := json.Unmarshal(raw, &days); err != nil {
		return nil, err
	}
	rows := []map[string]any{}
	pos, start := 0, (page-1)*30
	for _, day := range days {
		if week != "" && wanted != day.Weekday.ID {
			continue
		}
		for _, r := range day.Items {
			if pos >= start {
				var title any = optionalValue(r.Name)
				if r.NameCN != "" {
					title = r.NameCN
				}
				var image any = ""
				if r.Images != nil {
					image = optionalValue(r.Images.Large)
				}
				var vote any = 0
				if r.Rating != nil {
					vote = r.Rating.Score
				}
				rows = append(rows, map[string]any{"id": "BG:" + r.ID.String(), "orgid": r.ID, "title": title, "year": r.Air[:min(4, len(r.Air))], "type": "TV", "media_type": "电视剧", "vote": vote, "image": image, "overview": r.Summary, "url": r.URL, "weekday": day.Weekday.CN})
			}
			pos++
			// Old unfiltered calendars stop within each weekday's list separately.
			if pos >= start+30 {
				break
			}
		}
	}
	return rows, nil
}
