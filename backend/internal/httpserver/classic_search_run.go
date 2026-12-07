package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
	"github.com/0xforee/nas-tools/backend/internal/searchresults"
)

type classicSearchAPI struct {
	catalog mediaTitleCatalog
	search  *nativeExternalResourceSearch
	path    string
}

func classicSearchOwner(w http.ResponseWriter, r *http.Request, auth *nativeAuthentication) (string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	claims, err := auth.service.VerifyToken(r.Header.Get("Authorization"))
	if err != nil {
		writeAPIError(w, 401, 401, "登录状态无效或已过期")
		return "", false
	}
	user, err := auth.service.FindUser(r.Context(), claims.Username)
	if err != nil {
		writeAPIError(w, 401, 401, "当前账户不可用")
		return "", false
	}
	if !slices.Contains(user.Permissions, "资源搜索") {
		writeAPIError(w, 403, 403, "需要资源搜索权限")
		return "", false
	}
	return strconv.FormatInt(user.ID, 10) + ":" + user.Name, true
}

func allowClassicSearch(w http.ResponseWriter, r *http.Request, auth *nativeAuthentication) bool {
	_, ok := classicSearchOwner(w, r, auth)
	return ok
}

func (a classicSearchAPI) serve(w http.ResponseWriter, r *http.Request) {
	owner, ok := classicSearchOwner(w, r, a.search.auth)
	if !ok {
		return
	}
	web := r.URL.Path == "/do"
	fields, err := classicFormFields(w, r)
	if _, ok := fields["search_word"]; !ok || err != nil {
		writeAPIError(w, 400, 400, "搜索请求缺少有效关键词")
		return
	}
	quick := truthy(fields["unident"])
	if !web && text(fields["unident"]) != "" {
		v, err := strconv.Atoi(text(fields["unident"]))
		if err != nil {
			writeAPIError(w, 400, 400, "快速搜索标记无效")
			return
		}
		quick = v != 0
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	finish := a.search.progress.begin(owner)
	success := false
	defer func() { finish(success) }()
	code, message := a.run(ctx, fields, quick)
	success = code >= 0
	if web {
		reply := map[string]any{"code": code}
		if message != "" {
			reply["msg"] = message
		}
		writeJSON(w, 200, reply)
	} else {
		writeJSON(w, 200, map[string]any{"code": code, "success": code == 0, "message": message, "data": map[string]any{}})
	}
}

func classicFormFields(w http.ResponseWriter, r *http.Request) (map[string]any, error) {
	var err error
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	fields := map[string]any{}
	if r.URL.Path == "/do" {
		fields, err = decodeBrushFields(r.Body)
	} else {
		mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mt == "multipart/form-data" {
			err = r.ParseMultipartForm(256 << 10)
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
		} else {
			err = r.ParseForm()
		}
		for k := range r.PostForm {
			fields[k] = r.PostForm.Get(k)
		}
	}
	return fields, err
}

func (a classicSearchAPI) run(ctx context.Context, fields map[string]any, quick bool) (int, string) {
	input, ok := fields["search_word"].(string)
	if !ok || len(input) > 16<<10 {
		return -1, "搜索关键字无效"
	}
	if input == "" {
		return 0, ""
	}
	key, err := mediameta.ParseSearchKeyword(input)
	if err != nil || key.Title == "" {
		return -1, key.Content + " 未识别到搜索关键字！"
	}
	var target *classicKeywordMedia
	if !quick {
		kind := ""
		if key.TV || text(fields["media_type"]) != "" {
			kind = "tv"
		}
		if t := text(fields["media_type"]); t == "MOV" || t == "电影" {
			kind = "movie"
		}
		target, err = a.catalog.keywordMedia(ctx, kind, text(fields["tmdbid"]), key.Content)
		if err != nil {
			return -1, "媒体识别暂不可用"
		}
	}
	// Keep the native search list and the classic client's cross-request numeric IDs together.
	count, err := a.searchAndSave(ctx, key, target, fields["filters"])
	if err != nil {
		return -1, "资源检索或筛选未完成，请检查站点和搜索设置"
	}
	if count == 0 {
		return 1, key.Content + " 未搜索到任何资源"
	}
	return 0, ""
}

func (a classicSearchAPI) searchAndSave(ctx context.Context, key mediameta.SearchKeyword, target *classicKeywordMedia, filters any) (int, error) {
	cfg, err := a.search.config.Snapshot()
	if err != nil {
		return 0, err
	}
	batch, err := a.prepareBatch(ctx, target, cfg)
	if err != nil {
		return 0, err
	}
	// An explicit catalog ID supplies a title without the filename's season or
	// episode. Retain the user's release range before planning the site search.
	if batch.identity != nil {
		metadata, _, _, err := batch.parse(ctx, key.Content, "")
		if err != nil {
			return 0, err
		}
		episodes := metadata.Episodes
		if episodes.Season != nil {
			batch.identity.Season, batch.identity.EndSeason = episodes.Season, episodes.EndSeason
		}
		if episodes.Episode != nil {
			batch.identity.Episode, batch.identity.EndEpisode = episodes.Episode, episodes.EndEpisode
		}
	}
	raw, err := json.Marshal(filters)
	if err != nil {
		return 0, err
	}
	plan, err := buildResourceSearchPlan(ctx, resourceSearchPlanQuery{Keyword: key, Media: batch.identity, Filters: raw}, cfg, func(ctx context.Context, settings map[string]any, q tmdbDetailQuery) (map[string]any, error) {
		c, closeClient, err := recognitionAPIClient(settings, a.search.transport)
		if err != nil {
			return nil, err
		}
		defer closeClient()
		return fullTMDBDetail(ctx, settings, c.Transport, q)
	})
	if err != nil {
		return 0, err
	}
	batch.args = plan.Filters
	scope := &batch.scope
	scope.WantedSeasons, err = classicOrdinals(plan.Filters["season"])
	if err != nil {
		return 0, err
	}
	scope.WantedEpisodes, err = classicOrdinals(plan.Filters["episode"])
	if err != nil {
		return 0, err
	}
	scope.WantedYear = text(plan.Filters["year"])
	names, err := classicSiteNames(plan.Filters["site"])
	if err != nil {
		return 0, err
	}
	query := classicIndexerQuery{names: names, sites: batch.sites}
	if batch.identity != nil {
		query.kind = map[string]string{"电影": "movie", "电视剧": "tv", "动漫": "anime"}[batch.identity.Kind]
	}
	rows := []searchresults.Candidate{}
	for _, rawName := range plan.Names {
		name := text(rawName)
		nonce, err := refreshNonce()
		if err != nil {
			return 0, err
		}
		media := map[string]any{}
		if target != nil {
			media["id"] = target.TMDB["id"]
		}
		err = a.search.system.Transaction(ctx, func(tx *sql.Tx) error {
			return bus.PublishSignal(ctx, tx, "search.start", nonce, "WEB", map[string]any{"key_word": name, "media_info": media, "filter_args": plan.Filters, "search_type": "WEB"})
		})
		if err != nil {
			return 0, err
		}
		clean := classicIndexerKeyword(name)
		if clean == "" {
			continue
		}
		resources, err := a.search.fetchSelectedResources(ctx, clean, nil, nil, &query)
		if err != nil {
			return 0, err
		}
		for _, resource := range resources {
			candidate, err := batch.candidate(ctx, resource)
			if err != nil {
				return 0, err
			}
			if candidate != nil {
				rows = append(rows, *candidate)
			}
		}
		if len(rows) > 0 {
			break
		}
	}
	if len(rows) == 0 && query.failed != nil {
		return 0, query.failed
	}
	if len(rows) > 0 && target != nil {
		kind := text(target.TMDB["media_type"])
		artID := batch.identity.ID
		if kind == "tv" {
			artID = text(objectValue(target.TMDB["external_ids"])["tvdb_id"])
		}
		images := map[string]any{"backdrop": rows[0].Image, "poster": rows[0].Poster}
		catalogArtwork(ctx, a.search.transport, []catalogCandidate{{row: images, artID: artID, artKind: kind}})
		for i := range rows {
			rows[i].Image, rows[i].Poster = images["backdrop"], images["poster"]
		}
	}
	_, err = searchresults.Publish(ctx, a.path, searchresults.Publication{Mode: "web", Title: &key.Content, Identified: target != nil, Candidates: rows})
	return len(rows), err
}

func classicIndexerKeyword(name string) string {
	const separators = "、.。,，·:：;；!！'’\"“”()（）[]【】「」-—+|\\_/&#～~"
	clean := strings.Map(func(r rune) rune {
		if strings.ContainsRune(separators, r) {
			return ' '
		}
		if r == '\u200b' || r == '\u200c' || r == '\u200d' || r == '\ufeff' {
			return -1
		}
		return r
	}, name)
	return strings.Join(strings.Fields(clean), " ")
}

func classicSiteNames(raw any) ([]string, error) {
	switch v := raw.(type) {
	case nil:
		return nil, nil
	case string:
		if v == "" {
			return nil, nil
		}
		return []string{v}, nil
	case []any:
		var names []string
		for _, item := range v {
			name, ok := item.(string)
			if !ok || name == "" {
				return nil, errors.New("invalid site name")
			}
			names = append(names, name)
		}
		return names, nil
	default:
		return nil, errors.New("invalid site selection")
	}
}

func classicOrdinals(raw any) ([]int, error) {
	switch v := raw.(type) {
	case nil:
		return nil, nil
	case *int:
		if v == nil {
			return nil, nil
		}
		return []int{*v}, nil
	case []int:
		return v, nil
	case []any:
		var values []int
		for _, n := range v {
			i, err := strconv.Atoi(text(n))
			if err != nil {
				return nil, err
			}
			values = append(values, i)
		}
		return values, nil
	default:
		if text(v) == "" {
			return nil, nil
		}
		i, err := strconv.Atoi(text(v))
		return []int{i}, err
	}
}
