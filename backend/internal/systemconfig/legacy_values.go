package systemconfig

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

// OpenReader only connects to an existing application database. Compatibility
// reads must not create a schema or require write access to a NAS volume.
func OpenReader(path string) (*Store, error) {
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout%285000%29"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return &Store{database: db}, nil
}

// Older clients treat arrays and objects as JSON but keep ordinary text,
// including numeric downloader IDs, in its original string representation.
func legacyValue(raw sql.NullString) any {
	if !raw.Valid {
		return nil
	}
	s := strings.TrimSpace(raw.String)
	if (strings.HasPrefix(s, "[") || strings.HasPrefix(s, "{")) && json.Valid([]byte(s)) {
		return json.RawMessage(s)
	}
	return raw.String
}

func (store *Store) LegacyValue(ctx context.Context, key string) (any, error) {
	var raw sql.NullString
	err := store.database.QueryRowContext(ctx, "SELECT VALUE FROM SYSTEM_DICT WHERE TYPE='SystemConfig' AND KEY=? ORDER BY ID DESC LIMIT 1", key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return legacyValue(raw), err
}

func (store *Store) LegacyValues(ctx context.Context) (map[string]any, error) {
	rows, err := store.database.QueryContext(ctx, "SELECT KEY,VALUE FROM SYSTEM_DICT WHERE TYPE='SystemConfig' AND KEY IS NOT NULL ORDER BY ID")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := map[string]any{}
	for rows.Next() {
		var key string
		var raw sql.NullString
		if err := rows.Scan(&key, &raw); err != nil {
			return nil, err
		}
		values[key] = legacyValue(raw)
	}
	return values, rows.Err()
}
