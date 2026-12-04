// Package transferhistory manages the original organizer's history and unknown-media queue.
package transferhistory

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/initialsql"
	"github.com/0xforee/nas-tools/backend/internal/transfercache"
)

const historyFields = "MODE,TYPE,CATEGORY,TMDBID,TITLE,YEAR,SEASON_EPISODE,SOURCE,SOURCE_PATH,SOURCE_FILENAME,DEST,DEST_PATH,DEST_FILENAME,DATE"
const sameTransfer = "SOURCE_PATH=? AND SOURCE_FILENAME=? AND DEST_PATH=? AND DEST_FILENAME=?"

type RecordInput struct {
	Path, Target, Dest, Mode, Source, Type string
	Category, Title, Year, SeasonEpisode   *string
	TMDBID                                 *int64
	Resolve                                bool
}

type request struct {
	RecordInput
	ID, Limit, Offset int64
	Days              int
	Search, Season    string
}

var errInput = errors.New("invalid transfer history request")

func cleanPath(path string) string {
	if path == "" {
		return ""
	}
	clean := filepath.Clean(path)
	// POSIX normpath preserves exactly two leading slashes.
	if filepath.Separator == '/' && strings.HasPrefix(path, "//") && !strings.HasPrefix(path, "///") {
		return "/" + clean
	}
	return clean
}

func splitPath(path string) (dir, name string) {
	dir, name = filepath.Split(path)
	root := filepath.VolumeName(path)
	if strings.Trim(dir[len(root):], string(filepath.Separator)) != "" {
		dir = strings.TrimRight(dir, string(filepath.Separator))
	}
	return
}

func countRows(ctx context.Context, tx *sql.Tx, from string, args ...any) (int64, error) {
	var n int64
	err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+from, args...).Scan(&n)
	return n, err
}

// Check the affected count as old user databases may contain triggers that skip writes.
func change(ctx context.Context, tx *sql.Tx, want int64, stmt string, args ...any) error {
	result, err := tx.ExecContext(ctx, stmt, args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != want {
		return errors.New("incomplete transfer history change")
	}
	return err
}

// A pending Go job owns the snapshot until it resolves or detaches it.
func checkUnknownJobs(ctx context.Context, tx *sql.Tx, from string, args ...any) error {
	exists, err := countRows(ctx, tx, "sqlite_master WHERE type='table' AND name='GO_ORGANIZATION_UNKNOWN_LINKS'")
	if err != nil || exists == 0 {
		return err
	}
	n, err := countRows(ctx, tx, "GO_ORGANIZATION_UNKNOWN_LINKS WHERE STATE='pending' AND RECORD_ID IN (SELECT ID FROM "+from+")", args...)
	if err == nil && n != 0 {
		return errors.New("unknown record is assigned to an active organization job")
	}
	return err
}

func resolve(ctx context.Context, tx *sql.Tx, path string) error {
	if path == "" {
		return errInput
	}
	if err := checkUnknownJobs(ctx, tx, "TRANSFER_UNKNOWN WHERE PATH=?", path); err != nil {
		return err
	}
	n, err := countRows(ctx, tx, "TRANSFER_UNKNOWN WHERE PATH=?", path)
	if err != nil {
		return err
	}
	return change(ctx, tx, n, "UPDATE TRANSFER_UNKNOWN SET STATE='Y' WHERE PATH=?", path)
}

func RecordTx(ctx context.Context, tx *sql.Tx, q RecordInput) error {
	if q.Path == "" || q.TMDBID == nil || q.Mode == "" || q.Source == "" {
		return errInput
	}
	path := cleanPath(q.Path)
	dir, name := splitPath(path)
	destDir, destName := splitPath(cleanPath(q.Target))
	now := time.Now().Format("2006-01-02 15:04:05")
	var n int64
	if dir != "" && name != "" && destDir != "" && destName != "" {
		var err error
		n, err = countRows(ctx, tx, "TRANSFER_HISTORY WHERE "+sameTransfer, dir, name, destDir, destName)
		if err != nil {
			return err
		}
	}
	var err error
	if n > 0 {
		err = change(ctx, tx, n, "UPDATE TRANSFER_HISTORY SET DATE=? WHERE "+sameTransfer, now, dir, name, destDir, destName)
	} else {
		err = change(ctx, tx, 1, "INSERT INTO TRANSFER_HISTORY("+historyFields+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			q.Mode, q.Type, q.Category, q.TMDBID, q.Title, q.Year, q.SeasonEpisode, q.Source, dir, name, q.Dest, destDir, destName, now)
	}
	if err != nil {
		return err
	}
	if q.Resolve {
		if err := resolve(ctx, tx, path); err != nil {
			return err
		}
	}
	return transfercache.RecordPath(ctx, tx, path)
}

func RecordUnknownTx(ctx context.Context, tx *sql.Tx, path, dest, mode string) error {
	exists, err := countRows(ctx, tx, "sqlite_master WHERE type='table' AND name='TRANSFER_UNKNOWN'")
	if err != nil {
		return err
	}
	if exists == 0 {
		if _, err := tx.ExecContext(ctx, initialsql.TransferUnknown); err != nil {
			return err
		}
	}
	_, err = recordUnknown(ctx, tx, request{RecordInput: RecordInput{Path: path, Dest: dest, Mode: mode}})
	return err
}

// The result determines whether the original caller should include this file in its alert.
func recordUnknown(ctx context.Context, tx *sql.Tx, q request) (bool, error) {
	if q.Path == "" || q.Mode == "" {
		return false, errInput
	}
	path := cleanPath(q.Path)
	var total, pending int64
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*),COUNT(CASE WHEN STATE='N' THEN 1 END) FROM TRANSFER_UNKNOWN WHERE PATH=?", path).Scan(&total, &pending); err != nil {
		return false, err
	}
	if pending > 0 {
		return true, nil
	}
	if total > 0 {
		dir, name := splitPath(path)
		n, err := countRows(ctx, tx, "TRANSFER_HISTORY WHERE SOURCE_PATH=? AND SOURCE_FILENAME=?", dir, name)
		if err != nil || n > 0 {
			return false, err
		}
		if err := checkUnknownJobs(ctx, tx, "TRANSFER_UNKNOWN WHERE PATH=?", path); err != nil {
			return false, err
		}
		if err := change(ctx, tx, total, "DELETE FROM TRANSFER_UNKNOWN WHERE PATH=?", path); err != nil {
			return false, err
		}
	}
	return true, change(ctx, tx, 1, "INSERT INTO TRANSFER_UNKNOWN(PATH,DEST,MODE,STATE) VALUES(?,?,?,'N')", path, cleanPath(q.Dest), q.Mode)
}

func readRows(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]map[string]any, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := []map[string]any{}
	values := make([]any, len(names))
	pointers := make([]any, len(names))
	for i := range values {
		pointers[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(names))
		for i, key := range names {
			if raw, ok := values[i].([]byte); ok {
				row[key] = string(raw)
			} else {
				row[key] = values[i]
			}
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

const unknownFields = "ID,PATH,DEST,MODE,STATE"
const historySelect = "SELECT ID," + historyFields + " FROM TRANSFER_HISTORY"
const unknownSelect = "SELECT " + unknownFields + " FROM TRANSFER_UNKNOWN"

type PageResult struct {
	Total int64
	Rows  []map[string]any
}

func HistoryPage(ctx context.Context, tx *sql.Tx, search string, limit, offset int64) (PageResult, error) {
	return page(ctx, tx, request{Search: search, Limit: limit, Offset: offset}, false)
}

func UnknownPage(ctx context.Context, tx *sql.Tx, search string, limit, offset int64) (PageResult, error) {
	return page(ctx, tx, request{Search: search, Limit: limit, Offset: offset}, true)
}

func Pending(ctx context.Context, tx *sql.Tx) ([]map[string]any, error) {
	return readRows(ctx, tx, unknownSelect+" WHERE STATE='N' ORDER BY ID")
}

func page(ctx context.Context, tx *sql.Tx, q request, unknown bool) (PageResult, error) {
	from, fields, order := "TRANSFER_HISTORY WHERE 1=1", "ID,"+historyFields, "DATE DESC,ID DESC"
	var args []any
	if unknown {
		from, fields, order = "TRANSFER_UNKNOWN WHERE STATE='N'", unknownFields, "ID DESC"
	}
	if q.Search != "" {
		pattern := "%" + q.Search + "%"
		if unknown {
			from += " AND PATH LIKE ?"
			args = []any{pattern}
		} else {
			from += " AND (SOURCE_FILENAME LIKE ? OR TITLE LIKE ?)"
			args = []any{pattern, pattern}
		}
	}
	total, err := countRows(ctx, tx, from, args...)
	if err != nil {
		return PageResult{}, err
	}
	rows, err := readRows(ctx, tx, "SELECT "+fields+" FROM "+from+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(args, q.Limit, q.Offset)...)
	return PageResult{total, rows}, err
}

type DayCount struct {
	Kind  *string
	Day   string
	Count int
}

type reader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func DailyCounts(ctx context.Context, r reader, days int) ([]DayCount, error) {
	begin := time.Now().AddDate(0, 0, -days).Format("2006-01-02 15:04:05")
	rows, err := r.QueryContext(ctx, `SELECT TYPE, substr(DATE,1,10), COUNT(*) FROM TRANSFER_HISTORY WHERE DATE > ? GROUP BY TYPE, substr(DATE,1,10) ORDER BY DATE`, begin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []DayCount{}
	for rows.Next() {
		var row DayCount
		if err := rows.Scan(&row.Kind, &row.Day, &row.Count); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func apply(ctx context.Context, tx *sql.Tx, op string, q request) (any, error) {
	switch op {
	case "record":
		return true, RecordTx(ctx, tx, q.RecordInput)
	case "record-unknown":
		return recordUnknown(ctx, tx, q)
	case "resolve":
		return true, resolve(ctx, tx, cleanPath(q.Path))
	case "delete-history", "delete-unknown", "clear-pending":
		from := "TRANSFER_HISTORY WHERE ID=?"
		args := []any{q.ID}
		if op == "delete-unknown" {
			from = "TRANSFER_UNKNOWN WHERE ID=?"
		}
		if op == "clear-pending" {
			from = "TRANSFER_UNKNOWN WHERE STATE='N'"
			args = nil
		}
		if op != "delete-history" {
			if err := checkUnknownJobs(ctx, tx, from, args...); err != nil {
				return nil, err
			}
		}
		n, err := countRows(ctx, tx, from, args...)
		if err != nil {
			return nil, err
		}
		return true, change(ctx, tx, n, "DELETE FROM "+from, args...)
	case "history-page", "unknown-page":
		return page(ctx, tx, q, op == "unknown-page")
	case "history-id":
		return readRows(ctx, tx, historySelect+" WHERE ID=?", q.ID)
	case "media":
		stmt := historySelect + " WHERE TMDBID=?"
		args := []any{q.TMDBID}
		if q.Season != "" {
			stmt += " AND SEASON_EPISODE LIKE ?"
			args = append(args, "%"+q.Season+"%")
		} else if q.SeasonEpisode != nil {
			stmt += " AND SEASON_EPISODE=?"
			args = append(args, *q.SeasonEpisode)
		}
		return readRows(ctx, tx, stmt+" ORDER BY ID", args...)
	case "pending":
		return Pending(ctx, tx)
	case "unknown-id":
		return readRows(ctx, tx, unknownSelect+" WHERE ID=?", q.ID)
	case "statistics":
		return DailyCounts(ctx, tx, q.Days)
	case "unknown-count":
		return countRows(ctx, tx, "TRANSFER_UNKNOWN")
	default:
		return nil, errInput
	}
}
