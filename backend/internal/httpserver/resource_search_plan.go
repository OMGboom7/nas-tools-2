package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
)

// The classic indexers distinguish scalar quick-search ordinals from ranges
// of recognized episodes, and distinguish an unspecified season from season 0.
type resourceSearchPlanQuery struct {
	Keyword  mediameta.SearchKeyword
	Media    *resourceSearchIdentity
	Targeted bool
	Sites    any
	Filters  json.RawMessage
}

type resourceSearchIdentity struct {
	Title, Chinese, English, Original, Language, Kind, ID string
	Year                                                  any
	Keyword                                               any // A subscription can supply a single query or a list.
	Season, EndSeason, Episode, EndEpisode                *int
}

type resourceSearchPlan struct {
	Names   []any          `json:"names"`
	Filters map[string]any `json:"filters"`
	Season  *int           `json:"season"`
	Episode *int           `json:"episode"`
}

func searchRange(first, last *int) ([]int, error) {
	if first == nil || last != nil && *last < *first {
		return []int{}, nil
	}
	end := *first
	if last != nil {
		end = *last
	}
	if *first < 0 || end-*first > 10000 {
		return nil, errors.New("invalid search range")
	}
	values := make([]int, end-*first+1)
	for i := range values {
		values[i] = *first + i
	}
	return values, nil
}

type searchTitleLookup func(context.Context, map[string]any, tmdbDetailQuery) (map[string]any, error)

func (m resourceSearchIdentity) searchNames(ctx context.Context, targeted bool, settings map[string]any, lookup searchTitleLookup) ([]any, error) {
	custom := false
	switch keyword := m.Keyword.(type) {
	case string:
		custom = keyword != ""
	case []any:
		custom = len(keyword) != 0
	case nil:
	default:
		return nil, errors.New("invalid custom search keyword")
	}
	if targeted && custom {
		return []any{m.Keyword}, nil
	}

	local, english := m.Chinese, m.English
	if local == "" {
		local = m.Title
	}
	if english == "" {
		if m.Language == "en" {
			english = m.Original
		} else if numericTMDBID(m.ID) {
			kind, field := "tv", "name"
			if m.Kind == "电影" {
				kind, field = "movie", "title"
			}
			number, _ := strconv.ParseInt(strings.TrimSpace(m.ID), 10, 64)
			row, err := lookup(ctx, settings, tmdbDetailQuery{Kind: kind, ID: strconv.FormatInt(number, 10), Language: "en"})
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// A missing translation still allows searching the known title.
			if err == nil {
				english = text(row[field])
			}
		}
	}
	if truthy(objectValue(settings["laboratory"])["search_en_title"]) && english != "" {
		local, english = english, local
	}
	names := []any{}
	if local != "" {
		names = append(names, local)
	}
	if english != "" && english != local {
		names = append(names, english)
	}
	return names, nil
}

func buildResourceSearchPlan(ctx context.Context, q resourceSearchPlanQuery, settings map[string]any, lookup searchTitleLookup) (resourceSearchPlan, error) {
	key := q.Keyword
	p := resourceSearchPlan{Names: []any{}, Filters: map[string]any{"season": key.Season, "episode": key.Episode, "year": nil}}
	if key.Year != "" {
		p.Filters["year"] = key.Year
	}
	m := q.Media
	if m == nil {
		if q.Targeted || key.Title == "" {
			return p, errors.New("missing search title")
		}
		p.Names = append(p.Names, key.Title)
	} else {
		p.Season, p.Episode = m.Season, m.Episode
		if key.Season != nil && *key.Season != 0 {
			p.Season = key.Season
		}
		if key.Episode != nil && *key.Episode != 0 {
			p.Episode = key.Episode
		}
		seasons, err := searchRange(p.Season, m.EndSeason)
		if err != nil {
			return p, err
		}
		episodes, err := searchRange(p.Episode, m.EndEpisode)
		if err != nil {
			return p, err
		}
		p.Filters["season"] = nil
		if len(seasons) == 0 && len(episodes) > 0 {
			seasons = []int{1}
		}
		if p.Season != nil || len(seasons) != 0 {
			p.Filters["season"] = seasons
		}
		p.Filters["episode"], p.Filters["year"], p.Filters["type"] = episodes, m.Year, m.Kind
		p.Names, err = m.searchNames(ctx, q.Targeted, settings, lookup)
		if err != nil {
			return p, err
		}
	}
	if q.Targeted {
		p.Filters["site"], p.Filters["seeders"] = q.Sites, true
	}
	raw := q.Filters
	if len(raw) > 0 && raw[0] == '"' {
		var encoded string
		if err := json.Unmarshal(raw, &encoded); err != nil {
			return p, err
		}
		raw = []byte(strings.TrimSpace(encoded))
	}
	if len(raw) > 0 {
		var filters map[string]any
		d := json.NewDecoder(strings.NewReader(string(raw)))
		d.UseNumber()
		if d.Decode(&filters) != nil || d.Decode(new(any)) != io.EOF {
			return p, errors.New("invalid resource search filters")
		}
		maps.Copy(p.Filters, filters)
	}
	return p, nil
}

func ResourceSearchPlanCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	input := &io.LimitedReader{R: in, N: 1 << 20}
	d := json.NewDecoder(input)
	d.UseNumber()
	d.DisallowUnknownFields()
	var q resourceSearchPlanQuery
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || input.N == 0 {
		return errors.New("invalid resource search request")
	}
	var settings map[string]any
	if q.Media != nil {
		var err error
		settings, err = config.NewStore(path).Snapshot()
		if err != nil {
			return err
		}
	}
	p, err := buildResourceSearchPlan(ctx, q, settings, configuredTMDBDetail)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(p)
}
