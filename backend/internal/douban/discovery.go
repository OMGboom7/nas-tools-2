package douban

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

var collections = map[string]string{
	"dbom": "movie_showing", "dbhm": "movie_hot_gaia", "dbht": "tv_hot", "dbdh": "tv_animation",
	"dbnm": "movie_soon", "dbzy": "show_hot", "dbtop": "movie_top250", "dbct": "tv_chinese_best_weekly", "dbgt": "tv_global_best_weekly",
}

func IsCollection(name string) bool { return collections[name] != "" }

// Discovery uses the mobile catalog's original page order and provider IDs.
func (c Client) Discovery(ctx context.Context, collection, kind, sort, tags string, page int) ([]map[string]any, error) {
	params := url.Values{"start": {strconv.Itoa((page - 1) * 20)}, "count": {"20"}}
	field, path := "subject_collection_items", "/subject_collection/"+collections[collection]+"/items"
	if collection == "" && (kind == "movie" || kind == "tv") {
		field, path = "items", "/"+kind+"/recommend"
		if sort == "" {
			sort = "R"
		}
		params.Set("sort", sort)
		params.Set("tags", tags)
	} else if !IsCollection(collection) {
		return nil, ErrResponse
	}
	// The response also contains non-array fields (collection metadata and totals).
	var raw map[string]json.RawMessage
	if err := c.get(ctx, path, params, &raw); err != nil {
		return nil, err
	}
	var items []struct {
		ID       json.RawMessage
		Title    string
		Type     string
		Year     json.RawMessage
		Overview string `json:"card_subtitle"`
		Cover    struct{ URL string }
		CoverURL string `json:"cover_url"`
		Pic      struct{ Normal, Large string }
		Rating   struct{ Value json.Number }
	}
	if json.Unmarshal(raw[field], &items) != nil {
		return nil, ErrResponse
	}
	rows := make([]map[string]any, 0, len(items))
	for _, r := range items {
		id := ID(r.ID)
		if id == "" || r.Type != "tv" && r.Type != "movie" {
			continue
		}
		label, typ, image := "电视剧", "TV", r.Pic.Normal
		if r.Type == "movie" {
			label, typ, image = "电影", "MOV", r.Cover.URL
			if image == "" {
				image = r.CoverURL
			}
			if image == "" {
				image = r.Pic.Large
			}
		}
		if field == "items" && (image == "" || strings.Contains(image, "movie_large.jpg") || strings.Contains(image, "tv_normal.png")) {
			continue
		}
		image = strings.NewReplacer("s_ratio_poster", "m_ratio_poster", "jpg", "webp").Replace(image)
		y := strings.Trim(string(r.Year), `"`)
		if y == "" || y == "null" {
			prefix, _, _ := strings.Cut(r.Overview, "/")
			y = strings.TrimSpace(prefix)
			if _, err := strconv.Atoi(y); err != nil {
				y = ""
			}
		}
		vote, _ := r.Rating.Value.Float64()
		rows = append(rows, map[string]any{"id": "DB:" + id, "orgid": r.ID, "title": r.Title, "type": typ, "media_type": label, "year": y[:min(4, len(y))], "vote": vote, "image": image, "overview": r.Overview})
	}
	return rows, nil
}
