package organization

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/filetransfer"
	"github.com/0xforee/nas-tools/backend/internal/transfercache"
)

type directSync struct {
	db     *sql.DB
	locks  *JobLocks
	config *config.Store
	rules  *SyncRules
}

// A pending receipt survives an interruption between an external operation
// and its acknowledgement. Published receipts need only a local history write.
func openDirectSync(ctx context.Context, path string) (*directSync, error) {
	dbPath := (config.Application{Path: path}).UserDatabasePath()
	locks, err := OpenJobLocks(dbPath)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: dbPath, RawQuery: "mode=rw&_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	s := &directSync{db: db, locks: locks, config: config.NewStore(path)}
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS GO_DIRECT_SYNC_RECEIPTS (
	TARGET_KEY TEXT PRIMARY KEY, PATH TEXT NOT NULL,SRC TEXT NOT NULL,DEST TEXT NOT NULL,
	STATE TEXT NOT NULL CHECK(STATE IN ('pending','published')))`)
	if err == nil {
		err = s.finishPublished(ctx)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *directSync) finishPublished(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT PATH,SRC,DEST FROM GO_DIRECT_SYNC_RECEIPTS WHERE STATE='published'")
	if err != nil {
		return err
	}
	var published [][3]string
	for rows.Next() {
		var row [3]string
		if err := rows.Scan(&row[0], &row[1], &row[2]); err != nil {
			rows.Close()
			return err
		}
		published = append(published, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, row := range published {
		if err := transfercache.RecordSync(ctx, tx, row[0], row[1], row[2]); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM GO_DIRECT_SYNC_RECEIPTS WHERE STATE='published'"); err != nil {
		return err
	}
	return tx.Commit()
}

// Relative components are checked beneath each administrator-configured root.
// Configured root aliases themselves are allowed. The destination for a file
// is always its relative path, even if the source prefix recurs in its name.
func directRelative(source, path string) (string, error) {
	base, err := filepath.Abs(source)
	if err != nil {
		return "", err
	}
	file, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(base, file)
	if err != nil || !filepath.IsLocal(rel) {
		return "", ErrPath
	}
	return rel, nil
}

func directAncestors(root, rel string, create bool) error {
	if rel == "." {
		return nil
	}
	current := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) && create {
			if err = os.Mkdir(current, 0755); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			info, err = os.Lstat(current)
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return ErrPath
		}
	}
	return nil
}

func (s *directSync) file(ctx context.Context, r SyncRecord, path string) error {
	if r.Source == "" || r.Dest == "" || r.Rename != 0 {
		return ErrState
	}
	mode := r.Mode
	if mode == "" {
		mode = "copy"
	}
	mode, ok := SyncMode(mode)
	if !ok {
		return ErrMode
	}
	rel, err := directRelative(r.Source, path)
	if err != nil {
		return err
	}
	if ignoredSyncPath(path, true) {
		return nil
	}
	source, dest := filepath.Clean(r.Source), filepath.Clean(r.Dest)
	path = filepath.Clean(path)
	target := filepath.Join(dest, rel)
	if s.rules == nil {
		snapshot, err := s.config.Snapshot()
		if err != nil {
			return err
		}
		media, _ := snapshot["media"].(map[string]any)
		rules, err := CompileSyncRules(media)
		if err != nil {
			return err
		}
		s.rules = &rules
	}
	ignored, err := s.rules.Ignored(ctx, target)
	if err != nil || ignored {
		return err
	}
	physicalTarget := target
	if !RemoteMode(mode) {
		// Resolve configured root aliases for a shared destination lock.
		parent, err := directPhysicalPath(filepath.Dir(target))
		physicalTarget = filepath.Join(parent, filepath.Base(target))
		if err != nil {
			return err
		}
		base, err := directPhysicalPath(source)
		if err != nil {
			return err
		}
		if _, err := directRelative(base, physicalTarget); err == nil {
			return ErrPath
		}
	}
	physicalSource, err := directPhysicalPath(path)
	if err != nil {
		return err
	}
	driver := RemoteDriver(mode)
	if driver != "" {
		physicalTarget = strings.ReplaceAll(physicalTarget, `\`, "/")
		if driver == "minio" {
			physicalTarget = strings.TrimPrefix(physicalTarget, "/")
		}
	}
	key := Digest([]string{driver, recoveryPathKey(filepath.ToSlash(physicalTarget))})
	sourceLock := Digest([]string{"", recoveryPathKey(filepath.ToSlash(physicalSource))})
	release, err := s.locks.lockPaths(ctx, sourceLock[:2], key[:2])
	if err != nil {
		return err
	}
	defer release()
	fresh, err := readSync(ctx, s.db, r.ID)
	if err != nil {
		return err
	}
	if fresh.Source != r.Source || fresh.Dest != r.Dest || fresh.Mode != r.Mode || fresh.Enabled != r.Enabled || fresh.Rename != 0 {
		return ErrState
	}
	recorded, err := transfercache.SyncContains(ctx, s.db, path, dest)
	if err != nil || recorded {
		return err
	}
	var state string
	err = s.db.QueryRowContext(ctx, "SELECT STATE FROM GO_DIRECT_SYNC_RECEIPTS WHERE TARGET_KEY=?", key).Scan(&state)
	if err == nil {
		if state != "published" {
			return errors.New("上次转移结果未确认，请先核对目标文件和同步记录")
		}
		if err := s.finishPublished(ctx); err != nil {
			return err
		}
		recorded, err = transfercache.SyncContains(ctx, s.db, path, dest)
		if err != nil || recorded {
			return err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := directAncestors(source, filepath.Dir(rel), false); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrPath
	}
	if !RemoteMode(mode) {
		if rel != "." {
			if err := os.MkdirAll(dest, 0755); err != nil {
				return err
			}
			if err := directAncestors(dest, filepath.Dir(rel), true); err != nil {
				return err
			}
		} else if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		if info, err := os.Stat(target); err == nil && info.IsDir() {
			return ErrPath
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	var priorTarget os.FileInfo
	if mode == "move" {
		priorTarget, err = os.Lstat(target)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	result, err := s.db.ExecContext(ctx, "INSERT INTO GO_DIRECT_SYNC_RECEIPTS (TARGET_KEY,PATH,SRC,DEST,STATE) VALUES(?,?,?,?,'pending')", key, path, source, dest)
	if err := directReceiptWritten(result, err); err != nil {
		return err
	}
	err = filetransfer.Transfer(ctx, mode, path, target)
	// Persist the outcome even if the caller disconnected during transfer.
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err != nil {
		var exited *exec.ExitError
		if RemoteMode(mode) && (errors.As(err, &exited) || ctx.Err() != nil) {
			return fmt.Errorf("远端转移结果未确认，请核对目标文件: %w", err)
		}
		if mode == "move" {
			after, statErr := os.Lstat(target)
			if statErr == nil && (priorTarget == nil || !os.SameFile(priorTarget, after)) {
				return fmt.Errorf("目标文件已变化，请核对移动结果: %w", err)
			}
		}
		_, cleanup := s.db.ExecContext(persist, "DELETE FROM GO_DIRECT_SYNC_RECEIPTS WHERE TARGET_KEY=?", key)
		return errors.Join(err, cleanup)
	}
	result, err = s.db.ExecContext(persist, `INSERT OR REPLACE INTO GO_DIRECT_SYNC_RECEIPTS (TARGET_KEY,PATH,SRC,DEST,STATE) VALUES(?,?,?,?,'published')`, key, path, source, dest)
	if err := directReceiptWritten(result, err); err != nil {
		return err
	}
	return s.finishPublished(persist)
}

// An interrupted move can leave no source for the next directory walk.
// Wait for any live writer, then surface a remaining receipt without replay.
func (s *directSync) remainingReceipt(ctx context.Context, r SyncRecord) error {
	rows, err := s.db.QueryContext(ctx, "SELECT TARGET_KEY,PATH FROM GO_DIRECT_SYNC_RECEIPTS WHERE SRC=? AND DEST=? AND STATE='pending'", filepath.Clean(r.Source), filepath.Clean(r.Dest))
	if err != nil {
		return err
	}
	var pending [][2]string
	for rows.Next() {
		var row [2]string
		if err := rows.Scan(&row[0], &row[1]); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, row := range pending {
		key, path := row[0], row[1]
		if len(key) != 64 {
			return ErrState
		}
		release, err := s.locks.lockPaths(ctx, key[:2], key[:2])
		if err != nil {
			return err
		}
		var unresolved bool
		err = s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM GO_DIRECT_SYNC_RECEIPTS WHERE TARGET_KEY=? AND PATH=? AND STATE='pending')", key, path).Scan(&unresolved)
		release()
		if err != nil {
			return err
		}
		if unresolved {
			return fmt.Errorf("请核对上次转移结果：%s", path)
		}
	}
	return nil
}

func directReceiptWritten(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrState
	}
	return nil
}

// Acquire source and target buckets in the same order across all processes.
// A fixed namespace bounds the number of lock files on large media libraries.
func (s *JobLocks) lockPaths(ctx context.Context, source, target string) (func(), error) {
	keys := []string{source, target}
	slices.Sort(keys)
	var held []func()
	release := func() {
		for _, close := range held {
			close()
		}
	}
	for _, key := range slices.Compact(keys) {
		for {
			close, err := s.directGuard(ctx, "direct-sync-"+key)
			if err == nil {
				held = append(held, close)
				break
			}
			if !errors.Is(err, ErrBusy) {
				release()
				return nil, err
			}
			select {
			case <-ctx.Done():
				release()
				return nil, ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	return release, nil
}

// Resolve existing ancestors while allowing configured destinations to be created.
func directPhysicalPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	curr := abs
	for {
		p, err := filepath.EvalSymlinks(curr)
		if err == nil {
			tail, err := filepath.Rel(curr, abs)
			if err != nil {
				return "", err
			}
			return filepath.Join(p, tail), nil
		}
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(curr) == curr {
			return "", err
		}
		curr = filepath.Dir(curr)
	}
}

// DirectSyncEventCommand accepts an existing enabled record and the path seen
// by its watcher. The caller cannot supply a destination or a transfer mode.
func DirectSyncEventCommand(ctx context.Context, path string, in io.Reader) error {
	r := &io.LimitedReader{R: in, N: 64 << 10}
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	var q struct {
		ID   int64  `json:"id"`
		Path string `json:"path"`
	}
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || r.N == 0 || q.ID <= 0 || q.Path == "" {
		return ErrState
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	s, err := openDirectSync(ctx, path)
	if err != nil {
		return err
	}
	defer s.db.Close()
	rec, err := readSync(ctx, s.db, q.ID)
	if err != nil {
		return err
	}
	if rec.Enabled == 0 || rec.Rename != 0 {
		return ErrState
	}
	return s.file(ctx, rec, q.Path)
}
