package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

type personCredit struct {
	ID         *int64     `json:"id"`
	OriginalID *int64     `json:"orgid"`
	TMDBID     *int64     `json:"tmdbid"`
	Title      *string    `json:"title"`
	Type       string     `json:"type"`
	MediaType  string     `json:"media_type"`
	Year       string     `json:"year"`
	Vote       [1]float64 `json:"vote"`
	Image      string     `json:"image"`
	Overview   *string    `json:"overview"`
}

type personCreditsPage struct {
	Items []personCredit `json:"items"`
	Total int            `json:"total"`
}

func personCredits(ctx context.Context, store *config.Store, transport http.RoundTripper, id, kind string, page int) (personCreditsPage, error) {
	result := personCreditsPage{Items: []personCredit{}}
	if !numericTMDBID(id) {
		return result, errors.New("无效的人物编号")
	}
	settings, err := store.Snapshot()
	if err != nil {
		return result, err
	}
	app := objectValue(settings["app"])
	proxies := objectValue(app["proxies"])
	if text(proxies["https"]) != "" {
		transport, err = siteProxyTransport(transport, proxies, "https")
		if err != nil {
			return result, err
		}
		defer (&http.Client{Transport: transport}).CloseIdleConnections()
	}
	endpoint := "combined_credits"
	switch kind {
	case "MOV", "电影":
		endpoint = "movie_credits"
	case "":
	default:
		endpoint = "tv_credits"
	}
	adult := objectValue(settings["media"])["tmdb_include_adult"]
	extra := map[string]string{"include_adult": strconv.FormatBool(adult == true || adult == "True")}
	raw, err := requestTMDBDetail(ctx, settings, transport, "/person/"+strings.TrimSpace(id)+"/"+endpoint, "", extra, 16<<20)
	if err != nil {
		return result, err
	}
	var credits struct {
		ID   *int64
		Cast []struct {
			ID                    *int64
			Title, Name, Overview *string
			Type                  string      `json:"media_type"`
			Release               string      `json:"release_date"`
			Air                   string      `json:"first_air_date"`
			Poster                string      `json:"poster_path"`
			Vote                  json.Number `json:"vote_average"`
		}
	}
	if err := json.Unmarshal(raw, &credits); err != nil {
		return result, err
	}
	number, _ := strconv.ParseInt(strings.TrimSpace(id), 10, 64)
	if credits.Cast == nil || (credits.ID != nil && *credits.ID != number) {
		return result, errors.New("人物作品响应无效")
	}
	result.Total = len(credits.Cast)
	const size = 20
	if page == 0 {
		page = 1
	}
	// Older clients can use negative pages (Python slice offsets from the end).
	if page > result.Total/size+1 || page < -result.Total/size {
		return result, nil
	}
	start, end := (page-1)*size, page*size
	if page < 0 {
		start, end = max(0, result.Total+start), result.Total+end
	}
	imageBase := strings.TrimRight(text(app["tmdb_image_url"]), "/")
	if imageBase == "" {
		imageBase = "https://image.tmdb.org"
	}
	for _, entry := range credits.Cast[start:min(end, result.Total)] {
		entryType, label, title, date := "TV", "电视剧", entry.Name, entry.Air
		if endpoint == "movie_credits" || endpoint == "combined_credits" && entry.Type == "movie" {
			entryType, label, title = "MOV", "电影", entry.Title
			if entry.Release != "" {
				date = entry.Release
			}
		}
		var vote float64
		if entry.Vote != "" {
			v, err := entry.Vote.Float64()
			if err != nil {
				return result, err
			}
			vote, _ = strconv.ParseFloat(strconv.FormatFloat(v, 'f', 1, 64), 64)
		}
		result.Items = append(result.Items, personCredit{
			ID: entry.ID, OriginalID: entry.ID, TMDBID: entry.ID,
			Type: entryType, MediaType: label, Title: title, Year: date[:min(4, len(date))],
			Vote: [1]float64{vote}, Image: tmdbImageURL(imageBase, entry.Poster), Overview: entry.Overview,
		})
	}
	return result, nil
}

func PersonCreditsCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	page, err := personCreditsPageNumber(text(fields["page"]))
	if err != nil {
		return err
	}
	result, err := personCredits(ctx, config.NewStore(path), nil, text(fields["personid"]), text(fields["type"]), page)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result.Items)
}

func personCreditsPageNumber(raw string) (int, error) {
	if raw == "" {
		return 1, nil
	}
	return strconv.Atoi(strings.TrimSpace(raw))
}

func (api mediaDetailAPI) servePersonCredits(w http.ResponseWriter, r *http.Request) {
	if !api.authorize(w, r) {
		return
	}
	command := r.URL.Path == "/do"
	modern := r.Method == http.MethodGet
	var id, kind, pageText string
	switch {
	case modern:
		id, kind, pageText = r.PathValue("id"), r.URL.Query().Get("type"), r.URL.Query().Get("page")
		if !numericTMDBID(id) || kind != "" && kind != "MOV" && kind != "TV" {
			writeAPIError(w, 400, 400, "人物或作品类型无效")
			return
		}
	case command:
		fields, err := decodeBrushFields(r.Body)
		if err != nil {
			writeAPIError(w, 400, 400, "人物作品查询格式无效")
			return
		}
		id, kind, pageText = text(fields["personid"]), text(fields["type"]), text(fields["page"])
	default:
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		if err := r.ParseForm(); err != nil || !r.PostForm.Has("type") {
			writeAPIError(w, 400, 400, "缺少作品类型或表单无效")
			return
		}
		id, kind, pageText = r.PostForm.Get("personid"), r.PostForm.Get("type"), r.PostForm.Get("page")
	}
	page, err := personCreditsPageNumber(pageText)
	if err != nil || modern && page < 1 {
		writeAPIError(w, 400, 400, "页码无效")
		return
	}
	if id == "" {
		if command {
			writeJSON(w, 200, map[string]any{"code": 1, "msg": "未指定演员ID"})
		} else {
			writeJSON(w, 200, map[string]any{"code": 1, "success": false, "message": "未指定演员ID", "data": map[string]any{}})
		}
		return
	}
	result, err := personCredits(r.Context(), api.service.configStore, api.service.client.Transport, id, kind, page)
	if modern {
		if err != nil {
			writeAPIError(w, 502, 502, "人物作品暂时无法读取")
			return
		}
		if api.service.images != nil {
			for i := range result.Items {
				result.Items[i].Image = api.service.images.rewrite(result.Items[i].Image)
			}
		}
		writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": result})
		return
	}
	// The original form and web command returned an empty list on upstream failure.
	if err != nil {
		result.Items = []personCredit{}
	}
	if command {
		writeJSON(w, 200, map[string]any{"code": 0, "data": result.Items})
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "message": "", "data": map[string]any{"data": result.Items}})
}
