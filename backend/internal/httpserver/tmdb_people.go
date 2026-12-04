package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/scraper"
)

type tmdbPeople struct {
	settings    map[string]any
	transport   http.RoundTripper
	proxyClient *http.Client
	imageBase   string
}

func openTMDBPeople(store *config.Store, transport http.RoundTripper) (tmdbPeople, error) {
	settings, err := store.Snapshot()
	if err != nil {
		return tmdbPeople{}, err
	}
	app := objectValue(settings["app"])
	c := tmdbPeople{settings: settings, transport: transport, imageBase: classicImageBase(settings)}
	proxies := objectValue(app["proxies"])
	if text(proxies["https"]) != "" {
		c.transport, err = siteProxyTransport(transport, proxies, "https")
		if err != nil {
			return tmdbPeople{}, err
		}
		c.proxyClient = &http.Client{Transport: c.transport}
	}
	return c, nil
}

func (c tmdbPeople) close() {
	if c.proxyClient != nil {
		c.proxyClient.CloseIdleConnections()
	}
}

func (c tmdbPeople) read(ctx context.Context, path, language string, params map[string]string, limit int64, out any) error {
	if params == nil {
		params = map[string]string{}
	}
	adult := objectValue(c.settings["media"])["tmdb_include_adult"]
	params["include_adult"] = strconv.FormatBool(adult == true || adult == "True")
	raw, err := requestTMDBDetail(ctx, c.settings, c.transport, path, language, params, limit)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func (c tmdbPeople) aliases(ctx context.Context, id, language string) ([]string, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(id), 10, 64)
	if err != nil || n <= 0 {
		return nil, errors.New("人物编号无效")
	}
	var result struct {
		ID      int64
		Aliases []string `json:"also_known_as"`
	}
	if err := c.read(ctx, "/person/"+strconv.FormatInt(n, 10), language, nil, 2<<20, &result); err != nil {
		return nil, err
	}
	if result.ID != n {
		return nil, errors.New("人物编号不匹配")
	}
	if result.Aliases == nil {
		result.Aliases = []string{}
	}
	return result.Aliases, nil
}

func hasChineseName(name string) bool {
	return strings.ContainsFunc(name, func(r rune) bool { return r >= '一' && r <= '鿿' })
}

func displayPersonAlias(names []string) string {
	var last, simplified string
	count := 0
	for _, name := range names {
		if hasChineseName(name) {
			count++
			last = name
			if scraper.IsSimplifiedChinese(name) {
				simplified = name
			}
		}
	}
	if count == 1 {
		return last
	}
	return simplified
}

type personListingRow map[string]any

func (c tmdbPeople) portrait(path string) string {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return ""
	}
	return c.imageBase + "/t/p/h632" + path
}

func (c tmdbPeople) lookup(ctx context.Context, id, kind, keyword string) ([]personListingRow, error) {
	if id != "" {
		return c.cast(ctx, id, kind)
	}
	if strings.TrimSpace(keyword) == "" {
		return nil, errors.New("未指定TMDBID或关键字")
	}
	language := "en"
	if hasChineseName(keyword) {
		language = "zh"
	}
	var search struct {
		Results []struct {
			ID      int64
			Name    string
			Profile string `json:"profile_path"`
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if err := c.read(ctx, "/search/person", language, map[string]string{"query": keyword}, 2<<20, &search); err != nil {
		return nil, err
	}
	if search.Results == nil {
		return nil, errors.New("人物搜索响应无效")
	}
	// Fetch each person's aliases once. Individual failures keep the name from search.
	names := map[int64]*string{}
	for _, entry := range search.Results {
		if entry.ID > 0 && names[entry.ID] == nil {
			names[entry.ID] = new(string)
		}
	}
	ids := make(chan int64, len(names))
	for id := range names {
		ids <- id
	}
	close(ids)
	var workers sync.WaitGroup
	for range min(4, len(names)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for id := range ids {
				if ctx.Err() != nil {
					return
				}
				aliases, err := c.aliases(ctx, strconv.FormatInt(id, 10), language)
				if err == nil {
					*names[id] = displayPersonAlias(aliases)
				}
			}
		}()
	}
	workers.Wait()
	rows := make([]personListingRow, 0, len(search.Results))
	for _, entry := range search.Results {
		alias := ""
		if name := names[entry.ID]; name != nil {
			alias = *name
		}
		name, role := entry.Name, ""
		if alias != "" && alias != name {
			name, role = alias, name
		}
		rows = append(rows, personListingRow{"id": entry.ID, "name": name, "role": role, "image": c.portrait(entry.Profile)})
	}
	return rows, nil
}

func (c tmdbPeople) cast(ctx context.Context, id, kind string) ([]personListingRow, error) {
	if !numericTMDBID(id) {
		return nil, errors.New("媒体编号无效")
	}
	media := "tv"
	if kind == "MOV" || kind == "电影" {
		media = "movie"
	}
	var payload struct {
		ID   int64
		Cast []map[string]json.RawMessage
	}
	if err := c.read(ctx, "/"+media+"/"+strings.TrimSpace(id)+"/credits", "", nil, 8<<20, &payload); err != nil {
		return nil, err
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(id), 10, 64)
	if payload.ID != n || payload.Cast == nil {
		return nil, errors.New("演员列表与媒体不匹配")
	}
	return c.castRows(payload.Cast), nil
}

func (c tmdbPeople) castRows(entries []map[string]json.RawMessage) []personListingRow {
	rows := make([]personListingRow, 0, len(entries))
	for _, cast := range entries {
		var path string
		_ = json.Unmarshal(cast["profile_path"], &path)
		row := personListingRow{"role": cast["character"], "image": c.portrait(path), "profile": "https://www.themoviedb.org/person/" + string(cast["id"])}
		for _, key := range []string{"id", "gender", "known_for_department", "name", "original_name", "popularity", "cast_id", "credit_id", "order"} {
			row[key] = cast[key]
		}
		rows = append(rows, row)
	}
	return rows
}

func TMDBPeopleCommand(ctx context.Context, path, action string, in io.Reader, out io.Writer) error {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	people, err := openTMDBPeople(config.NewStore(path), nil)
	if err != nil {
		return err
	}
	defer people.close()
	var result any
	switch action {
	case "aliases":
		result, err = people.aliases(ctx, text(fields["personid"]), "")
	case "lookup":
		result, err = people.lookup(ctx, text(fields["tmdbid"]), text(fields["type"]), text(fields["keyword"]))
	default:
		return errors.New("未知人物查询")
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}

func (api mediaDetailAPI) servePeople(w http.ResponseWriter, r *http.Request) {
	if !api.authorize(w, r) {
		return
	}
	modern := r.Method == http.MethodGet
	query := r.URL.Query()
	id, kind, keyword := query.Get("tmdbid"), query.Get("type"), query.Get("keyword")
	if !modern {
		fields, err := decodeBrushFields(r.Body)
		if err != nil {
			writeAPIError(w, 400, 400, "人物查询格式无效")
			return
		}
		id, kind, keyword = text(fields["tmdbid"]), text(fields["type"]), text(fields["keyword"])
	}
	if id == "" && keyword == "" {
		if modern {
			writeAPIError(w, 400, 400, "未指定TMDBID或关键字")
		} else {
			writeJSON(w, 200, map[string]any{"code": 1, "msg": "未指定TMDBID或关键字"})
		}
		return
	}
	people, err := openTMDBPeople(api.service.configStore, api.service.client.Transport)
	var rows []personListingRow
	if err == nil {
		defer people.close()
		rows, err = people.lookup(r.Context(), id, kind, keyword)
	}
	if err != nil {
		if modern {
			writeAPIError(w, 502, 502, "人物资料暂时无法读取")
			return
		}
		rows = []personListingRow{}
	}
	if modern {
		if api.service.images != nil {
			for _, row := range rows {
				row["image"] = api.service.images.rewrite(text(row["image"]))
			}
		}
		writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": rows})
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "data": rows})
}
