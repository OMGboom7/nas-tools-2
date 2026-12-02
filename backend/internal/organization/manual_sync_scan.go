package organization

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
)

// A nil selection runs the enabled configurations in the same source order as
// the scheduler. An explicit list may also request a one-off run of a disabled
// configuration. Nothing in the request supplies a filesystem path.
func manualSyncRecords(ctx context.Context, db *sql.DB, ids []int64) ([]SyncRecord, error) {
	rows, err := db.QueryContext(ctx, "SELECT "+syncColumns+" FROM CONFIG_SYNC_PATHS ORDER BY SOURCE, ID")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var selected []SyncRecord
	byID := make(map[int64]SyncRecord)
	for rows.Next() {
		record, err := scanSync(rows)
		if err != nil {
			return nil, err
		}
		if ids == nil {
			if record.Enabled != 0 {
				selected = append(selected, record)
			}
		} else {
			byID[record.ID] = record
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if r, exists := byID[id]; exists {
			selected = append(selected, r)
			delete(byID, id)
		}
	}
	return selected, nil
}

func ignoredSyncPath(path string, direct bool) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part != "." && strings.HasPrefix(part, ".") || part == "@Recycle" || part == "#recycle" || strings.HasPrefix(part, "@eaDir") {
			return true
		}
	}
	return direct && strings.Contains(strings.ToLower(path), ".!qb")
}

// Scan the complete configuration before handing any of its paths to the
// transfer engine. Moves must not change the directory being enumerated.
func manualSyncPaths(ctx context.Context, record SyncRecord) ([]string, error) {
	paths := []string{}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	source := record.Source
	if source == "" {
		return paths, nil
	}
	info, err := os.Stat(source)
	if errors.Is(err, os.ErrNotExist) {
		return paths, nil
	}
	if err != nil {
		return nil, err
	}
	if ignoredSyncPath(source, record.Rename == 0) {
		return paths, nil
	}
	if !info.IsDir() {
		if info.Mode().IsRegular() {
			paths = append(paths, source)
		}
		return paths, nil
	}
	base, err := filepath.Abs(source)
	if err != nil {
		return nil, err
	}
	root, err := OpenRoot(base)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	// Preserve the configured spelling for existing SYNC_HISTORY keys.
	prefix := source
	if !os.IsPathSeparator(prefix[len(prefix)-1]) {
		prefix += string(filepath.Separator)
	}
	var walk func(string) error
	walk = func(relative string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		dir, err := root.Open(relative)
		if err != nil {
			return err
		}
		entries, err := dir.ReadDir(-1)
		dir.Close()
		if err != nil {
			return err
		}
		var subdirs []string
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			child := filepath.Join(relative, entry.Name())
			path := prefix + child
			if !utf8.ValidString(path) {
				return ErrPath
			}
			if ignoredSyncPath(path, record.Rename == 0) || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			if entry.IsDir() && record.Rename == 0 {
				subdirs = append(subdirs, child)
			} else if entry.IsDir() || entry.Type().IsRegular() && (record.Rename == 0 || FileKind(entry.Name()) == "media") {
				paths = append(paths, path)
			}
		}
		for _, sub := range subdirs {
			if err := walk(sub); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk("."); err != nil {
		return nil, err
	}
	return paths, nil
}

// ManualSyncScanCommand emits one complete inventory per configuration. The
// shared startup guard prevents an offline restore while this run is open.
func ManualSyncScanCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	return manualSyncCommand(ctx, path, in, out, false)
}

// ManualSyncRunCommand executes direct transfers in Go. The transition caller
// handles only the configurations that use recognition and renaming.
func ManualSyncRunCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	return manualSyncCommand(ctx, path, in, out, true)
}

func manualSyncCommand(ctx context.Context, path string, in io.Reader, out io.Writer, execute bool) error {
	reader := bufio.NewScanner(in)
	reader.Buffer(make([]byte, 4096), 1<<20)
	var request struct {
		IDs json.RawMessage `json:"ids"`
	}
	var values []string
	if !reader.Scan() || json.Unmarshal(reader.Bytes(), &request) != nil || json.Unmarshal(request.IDs, &values) != nil {
		return ErrState
	}
	var ids []int64
	if values != nil {
		ids = make([]int64, 0, len(values))
	}
	for _, value := range values {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil || id <= 0 {
			return ErrState
		}
		ids = append(ids, id)
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	u := url.URL{Scheme: "file", Path: (config.Application{Path: path}).UserDatabasePath(), RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	records, err := manualSyncRecords(ctx, db, ids)
	db.Close()
	if err != nil {
		return err
	}
	var direct *directSync
	if execute {
		direct, err = openDirectSync(ctx, path)
		if err != nil {
			return err
		}
		defer direct.db.Close()
	}
	encoder := json.NewEncoder(out)
	var scanErr error
	for _, r := range records {
		paths, err := manualSyncPaths(ctx, r)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			scanErr = err
			if err := encoder.Encode(map[string]any{"failed": r.ID}); err != nil {
				return err
			}
			continue
		}
		if execute && r.Rename == 0 {
			for _, source := range paths {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err := direct.file(ctx, r, source); err != nil {
					scanErr = err
					if err := encoder.Encode(map[string]any{"failed": r.ID, "path": source, "message": err.Error()}); err != nil {
						return err
					}
				}
			}
			if err := direct.remainingReceipt(ctx, r); err != nil {
				scanErr = err
				if err := encoder.Encode(map[string]any{"failed": r.ID, "message": err.Error()}); err != nil {
					return err
				}
			}
			continue
		}
		if len(paths) != 0 {
			if err := encoder.Encode(map[string]any{"source": r.Source, "dest": r.Dest, "unknown": r.Unknown, "mode": r.Mode, "rename": r.Rename != 0, "paths": paths}); err != nil {
				return err
			}
			// The next source can be this configuration's destination. Do not
			// observe it until the caller finishes the current transfers.
			if !reader.Scan() || reader.Text() != "next" {
				return ErrState
			}
		}
	}
	return scanErr
}
