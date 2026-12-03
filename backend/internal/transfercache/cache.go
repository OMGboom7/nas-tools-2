// Package transfercache owns the legacy file-transfer and direct-sync markers.
package transfercache

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"path/filepath"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	_ "modernc.org/sqlite"
)

type query struct {
	Path   string   `json:"path"`
	Paths  []string `json:"paths"`
	Source string   `json:"source"`
	Dest   string   `json:"dest"`
}

var errInput = errors.New("invalid transfer cache request")

// RecordPath also runs inside the Go organizer's successful transfer transaction.
func RecordPath(ctx context.Context, tx *sql.Tx, path string) error {
	if path == "" {
		return errInput
	}
	// Standalone organization stores can predate initialization of the legacy tables.
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS TRANSFER_BLACKLIST(ID INTEGER PRIMARY KEY,PATH TEXT);
		CREATE INDEX IF NOT EXISTS ix_TRANSFER_BLACKLIST_PATH ON TRANSFER_BLACKLIST(PATH)`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO TRANSFER_BLACKLIST(PATH) SELECT ? WHERE NOT EXISTS(SELECT 1 FROM TRANSFER_BLACKLIST WHERE PATH=?)`, path, path)
	if err != nil {
		return err
	}
	return verifyMarker(ctx, tx, "SELECT EXISTS(SELECT 1 FROM TRANSFER_BLACKLIST WHERE PATH=?)", path)
}

// RecordSync identifies a direct transfer by both source file and destination root.
func RecordSync(ctx context.Context, tx *sql.Tx, path, source, dest string) error {
	if path == "" || source == "" || dest == "" {
		return errInput
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS SYNC_HISTORY(ID INTEGER PRIMARY KEY,PATH TEXT,SRC TEXT,DEST TEXT);
		CREATE INDEX IF NOT EXISTS ix_SYNC_HISTORY_PATH ON SYNC_HISTORY(PATH)`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO SYNC_HISTORY(PATH,SRC,DEST) SELECT ?,?,? WHERE NOT EXISTS(SELECT 1 FROM SYNC_HISTORY WHERE PATH=? AND DEST=?)`, path, source, dest, path, dest)
	if err != nil {
		return err
	}
	return verifyMarker(ctx, tx, "SELECT EXISTS(SELECT 1 FROM SYNC_HISTORY WHERE PATH=? AND DEST=?)", path, dest)
}

func verifyMarker(ctx context.Context, tx *sql.Tx, query string, args ...any) error {
	var found bool
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&found); err != nil {
		return err
	}
	if !found {
		return errors.New("transfer cache marker not recorded")
	}
	return nil
}

type syncReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func SyncContains(ctx context.Context, reader syncReader, path, dest string) (bool, error) {
	exists, err := tableExists(ctx, reader, "SYNC_HISTORY")
	if err != nil || !exists {
		return false, err
	}
	var found bool
	err = reader.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM SYNC_HISTORY WHERE PATH=? AND DEST=?)", path, dest).Scan(&found)
	return found, err
}

func tableExists(ctx context.Context, tx syncReader, name string) (bool, error) {
	var exists bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name=? AND type='table')", name).Scan(&exists)
	return exists, err
}

func removeRows(ctx context.Context, tx *sql.Tx, candidates []string, path string) error {
	where := ""
	var args []any
	if path != "" {
		where = " WHERE PATH=?"
		args = []any{path}
	}
	var tables []string
	for _, table := range candidates {
		exists, err := tableExists(ctx, tx, table)
		if err != nil {
			return err
		}
		if exists {
			tables = append(tables, table)
		}
	}
	for _, table := range tables {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+where, args...); err != nil {
			return err
		}
	}
	// Older databases may have triggers. Verify both sets after both deletions.
	for _, table := range tables {
		var remains bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+table+where+")", args...).Scan(&remains); err != nil {
			return err
		}
		if remains {
			return errors.New("transfer cache removal incomplete")
		}
	}
	return nil
}

func apply(ctx context.Context, tx *sql.Tx, op string, q query) (any, error) {
	switch op {
	case "contains":
		// json_each preserves input order and repeated paths with one indexed lookup per item.
		if q.Paths == nil {
			return nil, errInput
		}
		exists, err := tableExists(ctx, tx, "TRANSFER_BLACKLIST")
		if err != nil || !exists {
			return make([]bool, len(q.Paths)), err
		}
		raw, err := json.Marshal(q.Paths)
		if err != nil {
			return nil, err
		}
		rows, err := tx.QueryContext(ctx, `SELECT EXISTS(SELECT 1 FROM TRANSFER_BLACKLIST b WHERE b.PATH=p.value) FROM json_each(?) p ORDER BY p.key`, string(raw))
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		found := make([]bool, 0, len(q.Paths))
		for rows.Next() {
			var present bool
			if err := rows.Scan(&present); err != nil {
				return nil, err
			}
			found = append(found, present)
		}
		return found, rows.Err()
	case "record":
		return true, RecordPath(ctx, tx, q.Path)
	case "sync-contains":
		return SyncContains(ctx, tx, q.Path, q.Dest)
	case "sync-record":
		return true, RecordSync(ctx, tx, q.Path, q.Source, q.Dest)
	case "remove":
		if q.Path == "" {
			return nil, errInput
		}
		return true, removeRows(ctx, tx, []string{"TRANSFER_BLACKLIST", "SYNC_HISTORY", "GO_DIRECT_SYNC_RECEIPTS", "GO_CLASSIC_TREE_PENDING"}, q.Path)
	case "clear-history":
		// The old history screen clears path markers only when it removes history.
		exists, err := tableExists(ctx, tx, "TRANSFER_HISTORY")
		if err != nil || !exists {
			return true, err
		}
		var hasRows bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM TRANSFER_HISTORY)").Scan(&hasRows); err != nil || !hasRows {
			return true, err
		}
		return true, removeRows(ctx, tx, []string{"TRANSFER_HISTORY", "TRANSFER_BLACKLIST"}, "")
	case "clear":
		return true, ClearTx(ctx, tx)
	default:
		return nil, errInput
	}
}

func execute(ctx context.Context, path, op string, q query) (any, error) {
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return nil, err
	}
	defer release()
	values := url.Values{"mode": {"rw"}, "_pragma": {"busy_timeout(5000)"}, "_txlock": {"immediate"}}
	if op == "contains" || op == "sync-contains" {
		values.Set("mode", "ro")
		values.Del("_txlock")
	}
	u := url.URL{Scheme: "file", Path: (config.Application{Path: path}).UserDatabasePath(), RawQuery: values.Encode()}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	result, err := apply(ctx, tx, op, q)
	if err != nil {
		return nil, err
	}
	return result, tx.Commit()
}

// Unprocessed reads all markers from one SQLite snapshot while retaining the
// original spellings and order expected by the recognition and history callers.
func Unprocessed(ctx context.Context, configPath string, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return paths, nil
	}
	keys := make([]string, len(paths))
	for i, path := range paths {
		keys[i] = filepath.Clean(path)
	}
	result, err := execute(ctx, configPath, "contains", query{Paths: keys})
	if err != nil {
		return nil, err
	}
	found, ok := result.([]bool)
	if !ok || len(found) != len(paths) {
		return nil, errInput
	}
	out := make([]string, 0, len(paths))
	for i, path := range paths {
		if !found[i] {
			out = append(out, path)
		}
	}
	return out, nil
}

func ClearTx(ctx context.Context, tx *sql.Tx) error {
	return removeRows(ctx, tx, []string{"TRANSFER_BLACKLIST", "SYNC_HISTORY", "GO_DIRECT_SYNC_RECEIPTS", "GO_CLASSIC_TREE_PENDING"}, "")
}

func Clear(ctx context.Context, path string) error {
	_, err := execute(ctx, path, "clear", query{})
	return err
}

func ClearHistory(ctx context.Context, path string) error {
	_, err := execute(ctx, path, "clear-history", query{})
	return err
}

func Command(ctx context.Context, path, op string, in io.Reader, out io.Writer) error {
	input := &io.LimitedReader{R: in, N: 8 << 20}
	d := json.NewDecoder(input)
	d.DisallowUnknownFields()
	var q query
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || input.N == 0 {
		return errInput
	}
	result, err := execute(ctx, path, op, q)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
