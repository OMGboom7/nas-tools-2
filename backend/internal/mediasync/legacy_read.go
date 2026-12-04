package mediasync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"path/filepath"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
)

// LegacyStatistics contains the original TEXT columns, including SQL NULL.
type LegacyStatistics struct {
	Movies  *string `json:"movie_count"`
	Series  *string `json:"tv_count"`
	Updated *string `json:"time"`
}

type mediaRowReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readLegacyStatistics(ctx context.Context, db mediaRowReader, server string) (*LegacyStatistics, error) {
	var result LegacyStatistics
	err := db.QueryRowContext(ctx, `SELECT MOVIE_COUNT, TV_COUNT, UPDATE_TIME FROM MEDIASYNC_STATISTICS WHERE SERVER=? ORDER BY ID LIMIT 1`, server).Scan(&result.Movies, &result.Series, &result.Updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &result, err
}

type IndexSelection struct {
	Season  *int `json:"season"`
	Episode *int `json:"episode"`
}

type legacyRead struct {
	Server     string           `json:"server"`
	Title      string           `json:"title"`
	Year       string           `json:"year"`
	TMDBID     string           `json:"tmdbid"`
	Movie      bool             `json:"movie"`
	Selections []IndexSelection `json:"selections"`
}

func legacyItemIDs(ctx context.Context, db mediaRowReader, q legacyRead) ([]*string, error) {
	result := make([]*string, len(q.Selections))
	if q.Server == "" || q.Title == "" || len(q.Selections) == 0 {
		return result, nil
	}
	query := "SELECT ITEM_ID, JSON FROM MEDIASYNC_ITEMS WHERE SERVER=?"
	args := []any{q.Server}
	if q.TMDBID != "" {
		// A title match carrying a different or missing TMDB ID was rejected by the old reader.
		query += " AND TMDBID=?"
		args = append(args, q.TMDBID)
	} else {
		query += " AND TITLE=?"
		args = append(args, q.Title)
		if q.Year != "" {
			query += " AND YEAR=?"
			args = append(args, q.Year)
		}
	}
	var id, raw *string
	err := db.QueryRowContext(ctx, query+" ORDER BY ID LIMIT 1", args...).Scan(&id, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}

	// The old index stores one JSON list for every season of the matched show.
	// Decode once even when a detail page is checking hundreds of episodes.
	seasons := map[float64]bool{}
	pairs := map[[2]float64]bool{}
	decoded := false
	for i, selection := range q.Selections {
		if selection.Season == nil && q.Movie {
			result[i] = id
			continue
		}
		if !decoded && raw != nil && *raw != "" {
			var episodes []struct {
				Season  any `json:"season_num"`
				Episode any `json:"episode_num"`
			}
			if err := json.Unmarshal([]byte(*raw), &episodes); err != nil {
				return nil, err
			}
			for _, entry := range episodes {
				season, ok := entry.Season.(float64)
				if !ok {
					continue
				}
				seasons[season] = true
				if episode, ok := entry.Episode.(float64); ok {
					pairs[[2]float64{season, episode}] = true
				}
			}
			decoded = true
		}
		season := float64(1)
		if selection.Season != nil {
			season = float64(*selection.Season)
		}
		if selection.Episode == nil && seasons[season] || selection.Episode != nil && pairs[[2]float64{season, float64(*selection.Episode)}] {
			result[i] = id
		}
	}
	return result, nil
}

// IndexedItems returns the cached item IDs for one title in selection order.
func IndexedItems(ctx context.Context, db mediaRowReader, server, title, year, id string, selections []IndexSelection) ([]*string, error) {
	return legacyItemIDs(ctx, db, legacyRead{Server: server, Title: title, Year: year, TMDBID: id, Selections: selections})
}

// IndexedTitleID applies the original unqualified movie or series lookup to
// an open snapshot. For series this checks season one, just as the classic page did.
func IndexedTitleID(ctx context.Context, db mediaRowReader, server, title, year, tmdbID string, movie bool) (*string, error) {
	ids, err := legacyItemIDs(ctx, db, legacyRead{Server: server, Title: title, Year: year, TMDBID: tmdbID, Movie: movie, Selections: []IndexSelection{{}}})
	if err != nil {
		return nil, err
	}
	return ids[0], nil
}

// LegacyReadCommand opens existing media.db read-only. Upgrades can display the
// original index before any Go snapshot or media-server connection exists.
func LegacyReadCommand(ctx context.Context, configPath, operation string, in io.Reader, out io.Writer) error {
	input := &io.LimitedReader{R: in, N: 4 << 20}
	decoder := json.NewDecoder(input)
	decoder.DisallowUnknownFields()
	var q legacyRead
	if decoder.Decode(&q) != nil || decoder.Decode(new(any)) != io.EOF || input.N == 0 {
		return ErrSnapshot
	}
	release, err := backuprestore.HoldStartup(configPath)
	if err != nil {
		return err
	}
	defer release()
	location := url.URL{Scheme: "file", Path: filepath.Join(filepath.Dir(configPath), "media.db"), RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", location.String())
	if err != nil {
		return err
	}
	defer db.Close()
	encoder := json.NewEncoder(out)
	switch operation {
	case "statistics":
		stats, err := readLegacyStatistics(ctx, db, q.Server)
		if err != nil {
			return err
		}
		if stats == nil {
			return encoder.Encode(map[string]any{})
		}
		return encoder.Encode(stats)
	case "items":
		ids, err := legacyItemIDs(ctx, db, q)
		if err != nil {
			return err
		}
		return encoder.Encode(ids)
	default:
		return ErrSnapshot
	}
}
