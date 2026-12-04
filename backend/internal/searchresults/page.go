package searchresults

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
	"github.com/0xforee/nas-tools/backend/internal/mediasync"
)

type MediaQuery struct {
	Movie bool   `json:"movie"`
	Title string `json:"title"`
	Year  string `json:"year"`
	ID    string `json:"id"`
}
type MediaState struct {
	Favorite     string  `json:"fav"`
	Subscription any     `json:"rssid"`
	ItemID       *string `json:"item_id"`
}

// Keep all titles in a response on the same user.db snapshot. Open media.db
// only when a title is not subscribed and needs the saved library index.
type pageReader struct {
	path    string
	user    *sql.Tx
	media   *sql.Tx
	mediaDB *sql.DB
	server  string
}

func withPageReader(ctx context.Context, path string, read func(context.Context, *pageReader) error) error {
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	db, err := openResultsDB((config.Application{Path: path}).UserDatabasePath(), "ro")
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r := pageReader{path: path, user: tx}
	defer func() {
		if r.media != nil {
			r.media.Rollback()
		}
		if r.mediaDB != nil {
			r.mediaDB.Close()
		}
	}()
	return read(ctx, &r)
}

func (r *pageReader) libraryID(ctx context.Context, q MediaQuery) (*string, error) {
	if q.Title == "" {
		return nil, nil
	}
	if err := r.openMedia(ctx); err != nil {
		return nil, err
	}
	return mediasync.IndexedTitleID(ctx, r.media, r.server, q.Title, q.Year, q.ID, q.Movie)
}

func (r *pageReader) openMedia(ctx context.Context) error {
	if r.media == nil {
		snap, err := config.NewStore(r.path).Snapshot()
		if err != nil {
			return err
		}
		media, _ := snap["media"].(map[string]any)
		r.server, _ = media["media_server"].(string)
		if r.server == "" {
			r.server = "emby"
		}
		r.mediaDB, err = openResultsDB(filepath.Join(filepath.Dir(r.path), "media.db"), "ro")
		if err != nil {
			return err
		}
		r.media, err = r.mediaDB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
	}
	return nil
}

// PageMediaState reads the subscription and the requested season/episode flags
// from the same database snapshots when a classic media page needs both.
func PageMediaState(ctx context.Context, path string, q MediaQuery, titleState bool, selections []mediasync.IndexSelection) (MediaState, []*string, error) {
	var state MediaState
	ids := make([]*string, len(selections))
	err := withPageReader(ctx, path, func(ctx context.Context, r *pageReader) error {
		var err error
		if titleState {
			state, err = r.state(ctx, q)
			if err != nil {
				return err
			}
		}
		if q.Title == "" || len(selections) == 0 {
			return nil
		}
		if err = r.openMedia(ctx); err != nil {
			return err
		}
		ids, err = mediasync.IndexedItems(ctx, r.media, r.server, q.Title, q.Year, q.ID, selections)
		return err
	})
	return state, ids, err
}

func (r *pageReader) state(ctx context.Context, q MediaQuery) (MediaState, error) {
	state := MediaState{Favorite: "0", Subscription: ""}
	if q.Title == "" {
		return state, nil
	}
	season := ""
	if q.ID == "" || strings.Trim(q.ID, "0123456789") != "" {
		q.ID = ""
		if !q.Movie {
			parsed, err := mediameta.Parse(q.Title, "")
			if err != nil {
				return state, err
			}
			q.Title = parsed.Title
			ep := parsed.Episodes
			if ep.Season != nil {
				season = fmt.Sprintf("S%02d", *ep.Season)
			} else if ep.TV {
				season = "S01"
			}
			if ep.EndSeason != nil {
				season += fmt.Sprintf("-S%02d", *ep.EndSeason)
			}
			if season != "" {
				q.Year = ""
			}
		}
	}
	table := "RSS_TVS"
	if q.Movie {
		table = "RSS_MOVIES"
	}
	if q.ID != "" {
		var id int64
		err := r.user.QueryRowContext(ctx, "SELECT ID FROM "+table+" WHERE TMDBID=? ORDER BY ID LIMIT 1", q.ID).Scan(&id)
		if err == nil {
			return MediaState{Favorite: "1", Subscription: id}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return state, err
		}
	}
	query := "SELECT ID, COALESCE(TMDBID,'') FROM " + table + " WHERE NAME=?"
	args := []any{q.Title}
	if q.Year != "" {
		query += " AND YEAR=?"
		args = append(args, q.Year)
	}
	if season != "" {
		query += " AND SEASON=?"
		args = append(args, season)
	}
	rows, err := r.user.QueryContext(ctx, query+" ORDER BY ID", args...)
	if err != nil {
		return state, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var existing string
		if err := rows.Scan(&id, &existing); err != nil {
			return state, err
		}
		if q.ID == "" || existing == "" || existing == q.ID {
			return MediaState{Favorite: "1", Subscription: id}, nil
		}
		// Old clients distinguish a conflicting same-title subscription (null)
		// from a title with no matching subscription at all (empty string).
		state.Subscription = nil
	}
	if err := rows.Err(); err != nil {
		return state, err
	}
	state.ItemID, err = r.libraryID(ctx, q)
	if state.ItemID != nil && *state.ItemID != "" {
		state.Favorite = "2"
	}
	return state, err
}

func MediaStates(ctx context.Context, path string, queries []MediaQuery) ([]MediaState, error) {
	states := make([]MediaState, 0, len(queries))
	err := withPageReader(ctx, path, func(ctx context.Context, r *pageReader) error {
		cache := map[MediaQuery]MediaState{}
		for _, q := range queries {
			state, ok := cache[q]
			if !ok {
				var err error
				state, err = r.state(ctx, q)
				if err != nil {
					return err
				}
				cache[q] = state
			}
			states = append(states, state)
		}
		return nil
	})
	return states, err
}

func SavedPage(ctx context.Context, path string) (map[string]any, error) {
	var page map[string]any
	err := withPageReader(ctx, path, func(ctx context.Context, r *pageReader) error {
		rows, err := readRows(ctx, r.user, nil)
		if err != nil {
			return err
		}
		titles := groupedTitles(rows)
		for _, key := range titles.keys {
			h := titles.values[key].header
			id, _ := h["tmdbid"].(string)
			if id == "" {
				continue
			}
			title, _ := h["title"].(string)
			year, _ := h["year"].(string)
			state, err := r.state(ctx, MediaQuery{Movie: h["type_key"] == "MOV", ID: id, Title: title, Year: year})
			if err != nil {
				return err
			}
			h["fav"], h["rssid"] = state.Favorite, state.Subscription
		}
		page = map[string]any{"total": len(rows), "result": titles}
		return nil
	})
	return page, err
}
