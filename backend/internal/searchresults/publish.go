package searchresults

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Candidate holds one release before projection into the shared classic search
// list. Existing indexers can supply text, numbers or null for database fields.
type Candidate struct {
	Source         *Source `json:"-"`
	Kind           string  `json:"kind"`
	Original       any     `json:"org_string"`
	Enclosure      any     `json:"enclosure"`
	Description    any     `json:"description"`
	Title          any     `json:"title"`
	Year           any     `json:"year"`
	Vote           any     `json:"vote_average"`
	Season         any     `json:"begin_season"`
	EndSeason      any     `json:"end_season"`
	Episode        any     `json:"begin_episode"`
	EndEpisode     any     `json:"end_episode"`
	Image          any     `json:"image"`
	Poster         any     `json:"poster"`
	TMDBID         any     `json:"tmdb_id"`
	Overview       any     `json:"overview"`
	Pixels         any     `json:"resource_pix"`
	Quality        any     `json:"resource_type"`
	Effect         any     `json:"resource_effect"`
	Video          any     `json:"video_encode"`
	ResourceOrder  any     `json:"res_order"`
	SiteOrder      any     `json:"site_order"`
	Seeders        any     `json:"seeders"`
	Peers          any     `json:"peers"`
	Size           int64   `json:"size"`
	Site           any     `json:"site"`
	PageURL        any     `json:"page_url"`
	Team           any     `json:"resource_team"`
	UploadFactor   any     `json:"upload_volume_factor"`
	DownloadFactor any     `json:"download_volume_factor"`
	Labels         any     `json:"labels"`
}

type Publication struct {
	// web ranks by resource priority, site priority and seeders. message adds
	// the media title first. append and replace preserve the supplied order.
	Mode       string
	Title      *string
	Identified bool
	Candidates []Candidate
}

func rankText(v any) string {
	switch value := v.(type) {
	case bool:
		if value {
			return "True"
		}
		return "False"
	case float64:
		return displayText(storedFactor(value))
	default:
		return displayText(value)
	}
}

func padded(v any, width int) string {
	s := rankText(v)
	return strings.Repeat("0", max(0, width-utf8.RuneCountInString(s))) + s
}

func (c Candidate) rank(message bool) string {
	key := padded(c.ResourceOrder, 3) + padded(c.SiteOrder, 3) + padded(c.Seeders, 10)
	if message {
		title := rankText(c.Title)
		return title + strings.Repeat(" ", max(0, 100-utf8.RuneCountInString(title))) + key
	}
	return key
}

func ordinalRange(prefix string, first, last any) string {
	if first == nil {
		return ""
	}
	label := prefix + padded(first, 2)
	if last != nil {
		label += "-" + prefix + padded(last, 2)
	}
	return label
}

func resultVote(v any) any {
	switch n := v.(type) {
	case nil, string, bool:
		if n == nil || n == "" || n == false {
			return "0"
		}
	case json.Number:
		if f, err := n.Float64(); err == nil && f == 0 {
			return "0"
		}
	case float64:
		if n == 0 {
			return "0"
		}
	case int:
		if n == 0 {
			return "0"
		}
	case int64:
		if n == 0 {
			return "0"
		}
	}
	return v
}

func (c Candidate) record(p Publication) (row, error) {
	if c.Size < 0 || c.Kind == "" {
		return nil, errInput
	}
	var title any
	var year any = ""
	if p.Title != nil {
		title = *p.Title
	}
	kind, season, episode, combined := "", "", "", ""
	if p.Identified {
		title, year = c.Title, c.Year
		switch c.Kind {
		case "电影":
			kind = "MOV"
		case "电视剧":
			kind = "TV"
		default:
			kind = "ANI"
		}
		season = ordinalRange("S", c.Season, c.EndSeason)
		episode = ordinalRange("E", c.Episode, c.EndEpisode)
		if kind != "MOV" {
			if season == "" {
				season = "S01"
			}
			combined = strings.TrimSpace(season + " " + episode)
		}
	}
	return row{
		"TORRENT_NAME": c.Original, "ENCLOSURE": c.Enclosure, "DESCRIPTION": c.Description,
		"TYPE": kind, "TITLE": title, "YEAR": year, "SEASON": season, "EPISODE": episode, "ES_STRING": combined,
		"VOTE": resultVote(c.Vote), "IMAGE": c.Image, "POSTER": c.Poster, "TMDBID": c.TMDBID, "OVERVIEW": c.Overview,
		"RES_TYPE":  map[string]any{"respix": c.Pixels, "restype": c.Quality, "reseffect": c.Effect, "video_encode": c.Video},
		"RES_ORDER": c.ResourceOrder, "SIZE": json.Number(strconv.FormatInt(c.Size, 10)), "SEEDERS": c.Seeders,
		"PEERS": c.Peers, "SITE": c.Site, "SITE_ORDER": c.SiteOrder, "PAGEURL": c.PageURL, "OTHERINFO": c.Team,
		"UPLOAD_VOLUME_FACTOR": c.UploadFactor, "DOWNLOAD_VOLUME_FACTOR": c.DownloadFactor, "NOTE": c.Labels,
	}, nil
}

// Publish commits the entire list before returning source indices in saved
// order. Message auto-download uses that same order when choosing candidates.
func Publish(ctx context.Context, path string, p Publication) ([]int, error) {
	if p.Candidates == nil {
		return nil, errInput
	}
	switch p.Mode {
	case "web", "message", "append", "replace":
	default:
		return nil, errInput
	}
	order := make([]int, len(p.Candidates))
	for i := range order {
		order[i] = i
	}
	if p.Mode == "web" || p.Mode == "message" {
		keys := make([]string, len(order))
		for i, c := range p.Candidates {
			keys[i] = c.rank(p.Mode == "message")
		}
		sort.SliceStable(order, func(i, j int) bool { return keys[order[i]] > keys[order[j]] })
	}
	rows := make([]row, len(order))
	sources := make([]*Source, len(order))
	for i, src := range order {
		r, err := p.Candidates[src].record(p)
		if err != nil {
			return nil, err
		}
		rows[i] = r
		sources[i] = p.Candidates[src].Source
	}
	err := withResultsDB(ctx, path, "rw", func(ctx context.Context, db *sql.DB) error {
		return writeRowsWithSources(ctx, db, rows, p.Mode != "append", sources)
	})
	if err != nil {
		return nil, err
	}
	return order, nil
}

func publishCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	var p Publication
	input := &io.LimitedReader{R: in, N: 64 << 20}
	decoder := json.NewDecoder(input)
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if decoder.Decode(&p) != nil || decoder.Decode(new(any)) != io.EOF || input.N == 0 {
		return errInput
	}
	order, err := Publish(ctx, path, p)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(order)
}
