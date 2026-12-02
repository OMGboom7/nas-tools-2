package organization

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/filetransfer"
	"github.com/0xforee/nas-tools/backend/internal/transfercache"
)

type classicTreeProgress struct{ db *sql.DB }

func openTreeProgress(ctx context.Context, configPath string, remote bool) (*classicTreeProgress, error) {
	path := (config.Application{Path: configPath}).UserDatabasePath()
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	if remote {
		_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS GO_CLASSIC_TREE_PENDING (
			TARGET_KEY TEXT PRIMARY KEY, PATH TEXT NOT NULL, REVISION TEXT NOT NULL, MODE TEXT NOT NULL)`)
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	return &classicTreeProgress{db: db}, nil
}

func (s *classicTreeProgress) record(ctx context.Context, source, key string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := transfercache.RecordPath(ctx, tx, filepath.Clean(source)); err != nil {
		return err
	}
	if key != "" {
		res, err := tx.ExecContext(ctx, "DELETE FROM GO_CLASSIC_TREE_PENDING WHERE TARGET_KEY=? AND PATH=?", key, source)
		if err := directReceiptWritten(res, err); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Record intent only for an unoccupied remote name. A later run can compare
// the complete remote content and finish a failed database acknowledgement.
func (s *classicTreeProgress) remoteFile(ctx context.Context, mode, target string, f classicTreeFile) (bool, error) {
	driver := RemoteDriver(mode)
	location := strings.ReplaceAll(target, `\`, "/")
	if driver == "minio" {
		location = strings.TrimPrefix(location, "/")
	}
	key := Digest([]string{driver, recoveryPathKey(location)})
	var source, revision, pendingMode string
	err := s.db.QueryRowContext(ctx, "SELECT PATH,REVISION,MODE FROM GO_CLASSIC_TREE_PENDING WHERE TARGET_KEY=?", key).Scan(&source, &revision, &pendingMode)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, exists, err := filetransfer.CompanionSize(ctx, mode, target)
		if err != nil || exists {
			return false, err
		}
		_, err = s.db.ExecContext(ctx, "INSERT INTO GO_CLASSIC_TREE_PENDING(TARGET_KEY,PATH,REVISION,MODE) VALUES(?,?,?,?)", key, f.source, f.revision, mode)
		if err != nil {
			return false, err
		}
	case err != nil:
		return false, err
	case f.source != source || f.revision != revision || mode != pendingMode:
		return false, ErrState
	}
	if _, err := filetransfer.CopyRemoteTreeFile(ctx, mode, f.source, target); err != nil {
		return false, err
	}
	if err := f.check(); err != nil {
		return false, err
	}
	if err := s.record(ctx, f.source, key); err != nil {
		return false, err
	}
	return true, nil
}
