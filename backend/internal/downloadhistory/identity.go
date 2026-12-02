package downloadhistory

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// Identity is a lookup hint. The organizer still verifies the provider's
// response before using a title or episode to construct a destination.
type Identity struct {
	Kind   string `json:"kind"`
	TMDBID string `json:"tmdbId"`
}

type IdentityScope struct {
	Path             string
	File             bool
	Downloader, Task string
}

func FindIdentity(ctx context.Context, dbPath string, scope IdentityScope) (*Identity, error) {
	u := url.URL{Scheme: "file", Path: dbPath, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var required, where, order string
	var fieldCount int
	var args []any
	// The source root for task completion can contain unrelated downloads.
	// Both downloader and task ID are required to identify that scope.
	switch {
	case scope.Task != "" && scope.Downloader != "":
		required, fieldCount = "'DOWNLOADER','DOWNLOAD_ID'", 5
		where = "DOWNLOADER=? AND DOWNLOAD_ID=?"
		args = []any{scope.Downloader, scope.Task}
	case scope.Path != "" && scope.Task == "" && scope.Downloader == "":
		required, fieldCount = "'SAVE_PATH'", 4
		source := filepath.Clean(scope.Path)
		parent := source
		if scope.File {
			parent = filepath.Dir(source)
		}
		where = "SAVE_PATH IN (?,?)"
		order = "(SAVE_PATH=?) DESC, "
		args = []any{source, parent, source}
	default:
		return nil, ErrInput
	}
	// Some earlier databases only tracked task ownership. They cannot supply
	// media identity. Without a date, row ID orders records within the scope.
	var present int
	var dated bool
	schemaQuery := "SELECT count(*) FILTER (WHERE upper(name) IN ('ID','TYPE','TMDBID'," + required + ")), count(*) FILTER (WHERE upper(name)='DATE') FROM pragma_table_info('DOWNLOAD_HISTORY')"
	if err := db.QueryRowContext(ctx, schemaQuery).Scan(&present, &dated); err != nil {
		return nil, err
	}
	if present != fieldCount {
		return nil, nil
	}
	if dated {
		order += "DATE DESC, "
	}
	query := "SELECT TYPE,TMDBID FROM DOWNLOAD_HISTORY WHERE " + where + " ORDER BY " + order + "ID DESC LIMIT 1"
	var kind, id sql.NullString
	err = db.QueryRowContext(ctx, query, args...).Scan(&kind, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// An exact row without a usable identity still shadows older rows and
	// the parent. Searching past it would associate another download.
	n, err := strconv.ParseInt(strings.TrimSpace(id.String), 10, 64)
	if err != nil || n <= 0 {
		return nil, nil
	}
	t := "tv"
	if kind.String == "MOV" || kind.String == "电影" {
		t = "movie"
	}
	return &Identity{Kind: t, TMDBID: strconv.FormatInt(n, 10)}, nil
}
