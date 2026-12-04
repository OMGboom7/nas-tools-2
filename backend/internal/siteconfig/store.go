package siteconfig

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrNotFound  = errors.New("site not found")
	ErrChanged   = errors.New("site changed during update")
	ErrDuplicate = errors.New("site name already exists")
)

type Site struct {
	ID       int64
	Name     string
	Priority string
	RSSURL   string
	SignURL  string
	Cookie   string
	APIKey   string
	Include  string
	Exclude  string
	Size     string
	Note     string
}

type Store struct {
	database *sql.DB
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create site database directory: %w", err)
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=rwc&_txlock=immediate&_pragma=busy_timeout(5000)"}).String()
	database, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open site database: %w", err)
	}
	database.SetMaxOpenConns(1)
	for _, statement := range []string{
		"CREATE TABLE IF NOT EXISTS CONFIG_SITE (ID INTEGER PRIMARY KEY AUTOINCREMENT, NAME TEXT, PRI TEXT, RSSURL TEXT, SIGNURL TEXT, COOKIE TEXT, APIKEY TEXT, INCLUDE TEXT, EXCLUDE TEXT, SIZE TEXT, NOTE TEXT)",
		"CREATE TABLE IF NOT EXISTS GO_SITE_REQUEST_LIMIT (SITE_ID INTEGER PRIMARY KEY, LAST_NS INTEGER NOT NULL, VISITS INTEGER NOT NULL)",
		"CREATE TRIGGER IF NOT EXISTS GO_SITE_REQUEST_LIMIT_DELETE AFTER DELETE ON CONFIG_SITE BEGIN DELETE FROM GO_SITE_REQUEST_LIMIT WHERE SITE_ID=OLD.ID; END",
		"CREATE TABLE IF NOT EXISTS INDEXER_STATISTICS (ID INTEGER NOT NULL PRIMARY KEY, INDEXER TEXT, TYPE TEXT, SECONDS INTEGER, RESULT TEXT, DATE TEXT)",
	} {
		if _, err := database.Exec(statement); err != nil {
			_ = database.Close()
			return nil, fmt.Errorf("initialize site database: %w", err)
		}
	}
	return &Store{database: database}, nil
}

// RecordBuiltinRequest keeps the original indexer history for resource browsing.
func (store *Store) RecordBuiltinRequest(ctx context.Context, name string, start time.Time, success bool) error {
	result := "N"
	if success {
		result = "Y"
	}
	now := time.Now()
	_, err := store.database.ExecContext(ctx, "INSERT INTO INDEXER_STATISTICS (INDEXER, TYPE, SECONDS, RESULT, DATE) VALUES (?, 'builtin', ?, ?, ?)",
		name, int64(now.Sub(start)/time.Second), result, now.Format(time.DateTime))
	return err
}

func (store *Store) List(ctx context.Context) ([]Site, error) {
	return ListIn(ctx, store.database)
}

// NoteByName reads the preferred matching site's settings without its credentials.
func (store *Store) NoteByName(ctx context.Context, name string) (string, error) {
	var note string
	err := store.database.QueryRowContext(ctx, "SELECT COALESCE(NOTE,'') FROM CONFIG_SITE WHERE NAME=? ORDER BY CAST(PRI AS INTEGER), ID LIMIT 1", name).Scan(&note)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return note, err
}

// ListIn reads the same ordered site projection within a caller's transaction.
func ListIn(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) ([]Site, error) {
	rows, err := db.QueryContext(ctx, siteSelect+" ORDER BY CAST(PRI AS INTEGER), ID")
	if err != nil {
		return nil, fmt.Errorf("list sites: %w", err)
	}
	defer rows.Close()
	items := make([]Site, 0)
	for rows.Next() {
		item, err := scanSite(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list sites: %w", err)
	}
	return items, nil
}

func (store *Store) Get(ctx context.Context, id int64) (Site, error) {
	return GetIn(ctx, store.database, id)
}

// GetIn reads a site with the same projection as Get inside a caller's transaction.
func GetIn(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id int64) (Site, error) {
	item, err := scanSite(db.QueryRowContext(ctx, siteSelect+" WHERE ID = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Site{}, ErrNotFound
	}
	return item, err
}

func (store *Store) Upsert(ctx context.Context, item Site) (Site, error) {
	return store.Save(ctx, item, nil)
}

// Save compares the version used to merge form fields inside the write transaction.
func (store *Store) Save(ctx context.Context, item Site, previous *Site) (Site, error) {
	transaction, err := store.database.BeginTx(ctx, nil)
	if err != nil {
		return Site{}, fmt.Errorf("begin site update: %w", err)
	}
	defer transaction.Rollback()
	var duplicate int
	if err := transaction.QueryRowContext(ctx, "SELECT COUNT(1) FROM CONFIG_SITE WHERE NAME = ? AND ID != ?", item.Name, item.ID).Scan(&duplicate); err != nil {
		return Site{}, fmt.Errorf("check duplicate site: %w", err)
	}
	if duplicate != 0 {
		return Site{}, ErrDuplicate
	}
	if item.ID == 0 {
		result, err := transaction.ExecContext(ctx, "INSERT INTO CONFIG_SITE (NAME, PRI, RSSURL, SIGNURL, COOKIE, APIKEY, INCLUDE, EXCLUDE, SIZE, NOTE) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)", item.Name, item.Priority, item.RSSURL, item.SignURL, item.Cookie, item.APIKey, item.Include, item.Exclude, item.Size, item.Note)
		if err != nil {
			return Site{}, fmt.Errorf("insert site: %w", err)
		}
		item.ID, err = result.LastInsertId()
		if err != nil {
			return Site{}, fmt.Errorf("read inserted site ID: %w", err)
		}
	} else {
		current, err := GetIn(ctx, transaction, item.ID)
		if err != nil {
			return Site{}, err
		}
		if previous != nil && *previous != current {
			return Site{}, ErrChanged
		}
		oldName := current.Name
		if _, err := transaction.ExecContext(ctx, "UPDATE CONFIG_SITE SET NAME=?, PRI=?, RSSURL=?, SIGNURL=?, COOKIE=?, APIKEY=?, INCLUDE=?, EXCLUDE=?, SIZE=?, NOTE=? WHERE ID=?", item.Name, item.Priority, item.RSSURL, item.SignURL, item.Cookie, item.APIKey, item.Include, item.Exclude, item.Size, item.Note, item.ID); err != nil {
			return Site{}, fmt.Errorf("update site: %w", err)
		}
		if oldName != item.Name {
			for _, table := range []string{"SITE_USER_INFO_STATS", "SITE_USER_SEEDING_INFO", "SITE_STATISTICS_HISTORY"} {
				var exists int
				if err := transaction.QueryRowContext(ctx, "SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&exists); err != nil {
					return Site{}, fmt.Errorf("check site history table: %w", err)
				}
				if exists != 0 {
					if _, err := transaction.ExecContext(ctx, "UPDATE "+table+" SET SITE=? WHERE SITE=?", item.Name, oldName); err != nil {
						return Site{}, fmt.Errorf("rename site history: %w", err)
					}
					var remaining bool
					if err := transaction.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+table+" WHERE SITE=?)", oldName).Scan(&remaining); err != nil {
						return Site{}, err
					}
					if remaining {
						return Site{}, ErrChanged
					}
				}
			}
		}
	}
	saved, err := GetIn(ctx, transaction, item.ID)
	if err != nil {
		return Site{}, err
	}
	if saved != item {
		return Site{}, ErrChanged
	}
	if err := transaction.Commit(); err != nil {
		return Site{}, fmt.Errorf("commit site update: %w", err)
	}
	return item, nil
}

func (store *Store) Delete(ctx context.Context, id int64) error {
	tx, err := store.database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "DELETE FROM CONFIG_SITE WHERE ID=?", id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if _, err := GetIn(ctx, tx, id); !errors.Is(err, ErrNotFound) {
		if err != nil {
			return err
		}
		return ErrChanged
	}
	if count == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

func (store *Store) UpdateCookie(ctx context.Context, id int64, cookie, note string) error {
	result, err := store.database.ExecContext(ctx, "UPDATE CONFIG_SITE SET COOKIE=?, NOTE=? WHERE ID=?", cookie, note, id)
	if err != nil {
		return fmt.Errorf("update site cookie: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read updated site count: %w", err)
	}
	if count == 0 {
		return ErrNotFound
	}
	return nil
}

func (store *Store) UpdateCookieAndAgent(ctx context.Context, id int64, cookie, agent string) error {
	transaction, err := store.database.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin site cookie update: %w", err)
	}
	defer transaction.Rollback()
	var raw string
	if err := transaction.QueryRowContext(ctx, "SELECT COALESCE(NOTE,'') FROM CONFIG_SITE WHERE ID=?", id).Scan(&raw); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return fmt.Errorf("read site attributes: %w", err)
	}
	encoded, err := CookieNote(raw, agent)
	if err != nil {
		return fmt.Errorf("encode site attributes: %w", err)
	}
	result, err := transaction.ExecContext(ctx, "UPDATE CONFIG_SITE SET COOKIE=?, NOTE=? WHERE ID=?", cookie, encoded, id)
	if err != nil {
		return fmt.Errorf("update site cookie: %w", err)
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		return errors.New("site cookie update was not acknowledged")
	}
	var savedCookie, savedNote string
	if err := transaction.QueryRowContext(ctx, "SELECT COALESCE(COOKIE,''), COALESCE(NOTE,'') FROM CONFIG_SITE WHERE ID=?", id).Scan(&savedCookie, &savedNote); err != nil {
		return fmt.Errorf("verify site cookie update: %w", err)
	}
	if savedCookie != cookie || savedNote != encoded {
		return errors.New("site cookie update was replaced")
	}
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("commit site cookie update: %w", err)
	}
	return nil
}

func (store *Store) Close() error { return store.database.Close() }

const siteSelect = "SELECT ID, COALESCE(NAME,''), COALESCE(PRI,''), COALESCE(RSSURL,''), COALESCE(SIGNURL,''), COALESCE(COOKIE,''), COALESCE(APIKEY,''), COALESCE(INCLUDE,''), COALESCE(EXCLUDE,''), COALESCE(SIZE,''), COALESCE(NOTE,'') FROM CONFIG_SITE"

type scanner interface{ Scan(...any) error }

func scanSite(row scanner) (Site, error) {
	var item Site
	err := row.Scan(&item.ID, &item.Name, &item.Priority, &item.RSSURL, &item.SignURL, &item.Cookie, &item.APIKey, &item.Include, &item.Exclude, &item.Size, &item.Note)
	if err != nil {
		return Site{}, err
	}
	return item, nil
}
