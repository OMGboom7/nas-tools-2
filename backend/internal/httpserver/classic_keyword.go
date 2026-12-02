package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/mediameta"
)

type classicKeywordQuery struct {
	Content, Kind, ID string
	Quick, Wait       bool
}

type classicKeywordMedia struct {
	Original string         `json:"original"`
	TMDB     map[string]any `json:"tmdb"`
	Title    any            `json:"title"`
	Year     any            `json:"year"`
	Season   []int          `json:"season,omitempty"`
	Episode  []int          `json:"episode,omitempty"`
	DoubanID string         `json:"douban_id,omitempty"`
}

type classicKeywordResult struct {
	Keyword mediameta.SearchKeyword `json:"keyword"`
	Media   *classicKeywordMedia    `json:"media"`
}

// Web searches and message/subscription selectors must agree about the media
// they pass to the indexers, including local title edits and the matched alias.
func (api mediaTitleCatalog) keywordMedia(ctx context.Context, kind, id, title string) (*classicKeywordMedia, error) {
	snapshot, err := api.service.configStore.Snapshot()
	if err != nil {
		return nil, err
	}
	if text(objectValue(snapshot["app"])["rmt_tmdbkey"]) == "" {
		return nil, nil
	}
	match, err := api.classicInfoIdentity(ctx, snapshot, kind, id, title, "")
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || match.row == nil {
		return nil, err
	}
	media := &classicKeywordMedia{Original: match.original, TMDB: match.row, Title: match.title, Year: match.year, Season: match.season, Episode: match.episode}
	if strings.HasPrefix(id, "DB:") {
		media.DoubanID = id[3:]
	}
	return media, nil
}

func classicKeywordCommand(ctx context.Context, path, op string, in io.Reader, out io.Writer) error {
	var q classicKeywordQuery
	if readMediaLookup(in, &q) != nil || (q.Kind != "" && q.Kind != "movie" && q.Kind != "tv" && q.Kind != "anime" && q.Kind != "unknown") {
		return errors.New("invalid search identity request")
	}
	var result classicKeywordResult
	if op == "web-keyword" {
		keyword, err := mediameta.ParseSearchKeyword(q.Content)
		if err != nil {
			return err
		}
		result.Keyword = keyword
		if q.Quick || keyword.Title == "" {
			return json.NewEncoder(out).Encode(result)
		}
		if q.Kind == "" && keyword.TV {
			q.Kind = "tv"
		}
	} else if q.ID == "" {
		return errors.New("missing media selector")
	}
	if q.Wait && strings.HasPrefix(q.ID, "DB:") {
		delay := time.NewTimer(time.Duration(10+rand.IntN(51)) * time.Second)
		defer delay.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-delay.C:
		}
	}
	return withMediaCatalog(path, func(api mediaTitleCatalog) error {
		var err error
		result.Media, err = api.keywordMedia(ctx, q.Kind, q.ID, result.Keyword.Content)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(result)
	})
}
