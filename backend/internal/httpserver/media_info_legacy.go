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

	"github.com/0xforee/nas-tools/backend/internal/mediameta"
	"github.com/0xforee/nas-tools/backend/internal/recognitioncache"
	"github.com/0xforee/nas-tools/backend/internal/scraper"
)

// The modal echoes the caller's selector (including DB:/BG:) separately from
// the resolved TMDB link. The saved-subscription path can run entirely offline.
func (api mediaTitleCatalog) classicInfo(ctx context.Context, fields map[string]any) (map[string]any, error) {
	kind, label, code := "tv", "电视剧", "TV"
	if t := text(fields["type"]); t == "MOV" || t == "电影" {
		kind, label, code = "movie", "电影", "MOV"
	}
	id, title, year := fields["id"], fields["title"], fields["year"]
	rid := fields["rssid"]
	hasRSS := classicSelectorPresent(rid)
	hasID := classicSelectorPresent(id)
	failed := func(message string) map[string]any {
		return map[string]any{"code": 1, "retmsg": message, "rssid": rid, "type_str": label}
	}
	result := map[string]any{"code": 0, "type": fields["type"], "type_str": label, "page": fields["page"], "tmdbid": id, "seasons": []tvSeasonOption{}}
	db, err := api.service.openNativeSubscriptionDatabase(ctx)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	table := subscriptionTable(code)
	if hasRSS {
		rid = text(rid)
		n, err := strconv.ParseInt(text(rid), 10, 64)
		if err != nil || n < 1 {
			return failed("无法查询到订阅信息"), nil
		}
		raw, err := readNativeSubscriptionRow(ctx, db, table, n)
		if err != nil {
			return nil, err
		}
		if raw == nil {
			return failed("无法查询到订阅信息"), nil
		}
		title, year = raw["NAME"], raw["YEAR"]
		var note map[string]any
		if text(raw["NOTE"]) != "" {
			if err = json.Unmarshal([]byte(text(raw["NOTE"])), &note); err != nil {
				return nil, err
			}
		}
		if text(raw["DESC"]) != "" && text(note["poster"]) != "" {
			result["rssid"], result["title"], result["year"] = rid, title, year
			result["overview"], result["poster_path"], result["vote_average"], result["release_date"] = raw["DESC"], note["poster"], note["vote"], note["release_date"]
			result["link_url"] = classicDetailURL(kind, text(raw["TMDBID"]))
			return result, nil
		}
	}
	snapshot, err := api.service.configStore.Snapshot()
	if err != nil {
		return nil, err
	}
	if text(objectValue(snapshot["app"])["rmt_tmdbkey"]) == "" {
		return failed("无法查询到TMDB信息"), nil
	}
	selector := ""
	if hasID {
		selector = text(id)
	}
	lookup, err := api.classicInfoIdentity(ctx, snapshot, kind, selector, text(title), text(year))
	if err != nil {
		return nil, err
	}
	if lookup.row == nil {
		return failed("无法查询到TMDB信息"), nil
	}
	row := lookup.row
	providerID := text(row["id"])
	actualKind := text(row["media_type"])
	if !hasID {
		id = row["id"]
	}
	result["tmdbid"], result["title"], result["year"] = id, lookup.title, lookup.year
	result["link_url"], result["overview"] = classicDetailURL(actualKind, providerID), row["overview"]
	vote, _ := strconv.ParseFloat(strconv.FormatFloat(number(row["vote_average"]), 'f', 1, 64), 64)
	result["vote_average"] = vote
	result["poster_path"] = api.classicPoster(ctx, snapshot, row, actualKind)
	if kind == "movie" {
		result["release_date"] = row["release_date"]
	} else {
		result["release_date"] = row["first_air_date"]
		var detail tmdbMediaDetails
		seasons, err := json.Marshal(row["seasons"])
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(seasons, &detail.Seasons); err != nil {
			return nil, err
		}
		result["seasons"] = classicTVSeasons(detail)
	}
	if !hasRSS {
		rid, err = classicInfoSubscriptionID(ctx, db, table, text(lookup.title), text(id))
		if err != nil {
			return nil, err
		}
	}
	result["rssid"] = rid
	return result, nil
}

// A JSON zero is an absent selector in the old modal. Form strings stay literal.
func classicSelectorPresent(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return v != ""
	case json.Number:
		return number(v) != 0
	case bool:
		return v
	default:
		return text(v) != ""
	}
}

func classicImageBase(settings map[string]any) string {
	if base := strings.TrimRight(text(objectValue(settings["app"])["tmdb_image_url"]), "/"); base != "" {
		return base
	}
	return "https://image.tmdb.org"
}

func classicDetailURL(kind, id string) string {
	if id == "" {
		return ""
	}
	if strings.HasPrefix(id, "DB:") {
		return "https://movie.douban.com/subject/" + strings.TrimPrefix(id, "DB:")
	}
	return "https://www.themoviedb.org/" + kind + "/" + id
}

// Old clients distinguish no subscription ("") from a conflicting namesake (null).
func classicInfoSubscriptionID(ctx context.Context, db *sql.DB, table, title, id string) (any, error) {
	if title == "" {
		return "", nil
	}
	var rid int64
	var stored string
	err := db.QueryRowContext(ctx, `SELECT ID,COALESCE(TMDBID,'') FROM `+table+`
 WHERE TMDBID=? OR NAME=? ORDER BY CASE WHEN TMDBID=? THEN 0 WHEN COALESCE(TMDBID,'')='' THEN 1 ELSE 2 END,ID LIMIT 1`, id, title, id).Scan(&rid, &stored)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return nil, err
	}
	if stored != "" && stored != id {
		return nil, nil
	}
	return rid, nil
}

type classicInfoMatch struct {
	original        string
	season, episode []int
	row             map[string]any
	title, year     any
}

func (api mediaTitleCatalog) classicInfoIdentity(ctx context.Context, snapshot map[string]any, kind, id, title, year string) (classicInfoMatch, error) {
	var empty classicInfoMatch
	var appendFields *string
	if id != "" {
		all := "all"
		appendFields = &all
	}
	detail := func(kind, id string) (map[string]any, error) {
		c, closeClient, err := recognitionAPIClient(snapshot, api.service.client.Transport)
		if err != nil {
			return nil, err
		}
		defer closeClient()
		return fullTMDBDetail(ctx, snapshot, c.Transport, tmdbDetailQuery{Kind: kind, ID: id, Append: appendFields, Localize: true})
	}
	titles := []string{title}
	switch {
	case strings.HasPrefix(id, "DB:"), strings.HasPrefix(id, "BG:"):
		var original, local string
		var err error
		if strings.HasPrefix(id, "BG:") {
			kind = "tv"
			original, local, year, err = api.service.fetchNativeBangumiIdentity(ctx, id[3:])
		} else {
			subject, lookupErr := api.service.classicDoubanSubject(ctx, id[3:], kind)
			if lookupErr != nil {
				return empty, nil
			}
			original, local, year = subject.Original, subject.Title, subject.Year
			if kind == "" {
				kind = subject.Kind
			}
		}
		if err != nil {
			return empty, nil
		}
		titles = []string{original}
		if local != original {
			titles = append(titles, local)
		}
	case id != "":
		n, err := strconv.ParseInt(strings.TrimSpace(id), 10, 64)
		if err != nil || n <= 0 {
			return empty, nil
		}
		if kind != "movie" {
			kind = "tv"
		}
		row, err := detail(kind, strconv.FormatInt(n, 10))
		if err != nil {
			return empty, nil
		}
		match := classicMatchedInfo(row, "", nil)
		match.original = text(match.title)
		return match, nil
	}
	for _, candidate := range titles {
		if strings.TrimSpace(candidate) == "" {
			continue
		}
		raw := strings.TrimSpace(candidate + " " + year)
		processed, err := api.service.words.Process(ctx, raw)
		if err != nil {
			return empty, err
		}
		opts, err := mediameta.ReadLabelOptions(ctx, api.service.systemConfig)
		if err != nil {
			return empty, err
		}
		meta, err := mediameta.ParseCatalogTitle(ctx, processed.Title, opts)
		if err != nil {
			continue
		}
		fields, _ := classicLocalTitle(raw, processed, meta)
		meta.Title = classicLookupName(fields)
		if meta.Title == "" {
			continue
		}
		lookupKind := kind
		if lookupKind == "" {
			lookupKind = "movie"
			if meta.Episodes.TV {
				lookupKind = "tv"
			}
		}
		key := recognitionKey(meta, lookupKind)
		expire := recognitioncache.ExpireEnabled(snapshot)
		stored, err := recognitioncache.Run(ctx, api.service.databasePath, "get", recognitioncache.Request{Key: key}, expire)
		cached, _ := stored.(recognitioncache.Entry)
		if err != nil {
			return empty, err
		}
		if cached != nil {
			if !numericTMDBID(cached.ID()) {
				continue
			}
			cacheKind := "tv"
			if cached.Field("type") == "电影" {
				cacheKind = "movie"
			}
			row, err := detail(cacheKind, cached.ID())
			if err != nil {
				continue
			}
			match := classicMatchedInfo(row, meta.Year, cached)
			match.original = raw
			return match, nil
		}
		season := 0
		if meta.Episodes.Season != nil {
			season = *meta.Episodes.Season
		}
		match, err := lookupParsedMedia(ctx, snapshot, api.service.client.Transport, recognitionLookup{Title: meta.Title, Raw: raw, Kind: lookupKind, Mode: "title", Year: meta.Year, Season: season, Localize: true, Append: appendFields})
		if err != nil {
			continue
		} // Only confirmed misses enter the negative cache.
		entry := recognitioncache.Entry{"id": 0}
		value := classicMatchedInfo(match.Row, meta.Year, nil)
		if match.Row != nil {
			label := "电视剧"
			if text(match.Row["media_type"]) == "movie" {
				label = "电影"
			}
			entry = recognitioncache.Entry{"id": match.Row["id"], "type": label, "title": value.title, "year": classicInfoYear(match.Row), "poster_path": match.Row["poster_path"], "backdrop_path": match.Row["backdrop_path"]}
		}
		_, err = recognitioncache.Run(ctx, api.service.databasePath, "put", recognitioncache.Request{Entries: map[string]recognitioncache.Entry{key: entry}}, expire)
		if err != nil {
			return empty, err
		}
		if value.row != nil {
			value.original = raw
			if match.TV {
				value.season, value.episode = match.Season, match.Episode
			}
			return value, nil
		}
	}
	return empty, nil
}

func classicInfoYear(row map[string]any) any {
	date := row["release_date"]
	if row["media_type"] == "tv" {
		date = row["first_air_date"]
	}
	if s := text(date); len(s) >= 4 {
		return s[:4]
	}
	return date
}
func classicMatchedInfo(row map[string]any, parsedYear string, cached recognitioncache.Entry) classicInfoMatch {
	title := row["title"]
	if row["media_type"] == "tv" {
		title = row["name"]
	}
	year := classicInfoYear(row)
	if text(year) == "" {
		year = brushOptionalText(parsedYear)
	}
	if cached.Field("title") != "" {
		title = cached["title"]
	}
	if cached.Field("year") != "" {
		year = cached["year"]
	}
	return classicInfoMatch{row: row, title: title, year: year}
}
func classicMediaInfoCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	return withMediaCatalog(path, func(api mediaTitleCatalog) error {
		result, err := api.classicInfo(ctx, fields)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(result)
	})
}
func (api mediaTitleCatalog) serveClassicInfo(w http.ResponseWriter, r *http.Request) {
	if !api.authorize(w, r) {
		return
	}
	command := r.URL.Path == "/do"
	fields := map[string]any{}
	if command {
		var err error
		fields, err = decodeBrushFields(r.Body)
		if err != nil {
			writeAPIError(w, 400, 400, "媒体信息查询参数无效")
			return
		}
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		if r.ParseForm() != nil || !r.PostForm.Has("type") {
			writeAPIError(w, 400, 400, "缺少媒体类型")
			return
		}
		for _, key := range []string{"type", "id", "title", "year", "rssid"} {
			if r.PostForm.Has(key) {
				fields[key] = r.PostForm.Get(key)
			}
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 150*time.Second)
	defer cancel()
	result, err := api.classicInfo(ctx, fields)
	if err != nil {
		writeAPIError(w, 503, 503, "媒体信息查询暂不可用")
		return
	}
	if command {
		writeJSON(w, 200, result)
		return
	}
	code, msg := result["code"], text(result["retmsg"])
	delete(result, "code")
	delete(result, "retmsg")
	writeJSON(w, 200, map[string]any{"code": code, "success": code == 0, "message": msg, "data": result})
}

func (api mediaTitleCatalog) classicPoster(ctx context.Context, snapshot, row map[string]any, actualKind string) string {
	poster := tmdbImageURL(classicImageBase(snapshot), text(row["poster_path"]))
	if poster == "" {
		artID := text(row["id"])
		if actualKind == "tv" {
			artID = text(objectValue(row["external_ids"])["tvdb_id"])
		}
		if numericTMDBID(artID) {
			c, closeClient, err := recognitionAPIClient(snapshot, api.service.client.Transport)
			if err == nil {
				defer closeClient()
				deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				art, _ := (scraper.Client{Transport: c.Transport}).Fanart(deadline, actualKind, artID)
				poster = art.Images["poster"]
			}
		}
	}
	return poster
}
