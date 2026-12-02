package organization

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/0xforee/nas-tools/backend/internal/filetransfer"
	"github.com/0xforee/nas-tools/backend/internal/fsutil"
)

type classicCompanionChange struct {
	source, sourceRevision string
	target, backup         string
	installed              os.FileInfo
}

// Keep the original audio until the main movie has been published. When a
// later subtitle or the movie fails, unwind the already published sidecars.
func (c classicCompanionChange) finish(published bool) error {
	if !published {
		if !sameClassicEntry(c.target, c.installed) {
			return fmt.Errorf("附件已变化，请核对 %s 和原版本 %s", c.target, c.backup)
		}
		if c.backup == "" {
			return os.Remove(c.target)
		}
		if err := os.Rename(c.backup, c.target); err != nil {
			return fmt.Errorf("请从 %s 恢复附件：%w", c.backup, err)
		}
	} else if c.backup != "" {
		if err := os.Remove(c.backup); err != nil {
			return err
		}
	}
	if c.backup != "" {
		return os.Remove(filepath.Dir(c.backup))
	}
	return nil
}

func installClassicCompanion(ctx context.Context, dir *os.File, q companionRequest, f companionFile) (*classicCompanionChange, error) {
	dst, exists, err := f.destination(ctx, q)
	if err != nil || dst == "" {
		return nil, err
	}
	change := &classicCompanionChange{target: dst, source: f.source}
	change.sourceRevision, err = ClassicFileRevision(f.source)
	if err != nil {
		return nil, err
	}
	tmp, err := createClassicStage(ctx, dir, companionRequest{Mode: q.Mode, Source: f.source}, f.info)
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp)
	if !sameClassicEntry(f.source, f.info) {
		return nil, ErrPath
	}
	change.installed, err = os.Lstat(tmp)
	if err != nil {
		return nil, err
	}
	if exists {
		hold, err := os.MkdirTemp(dir.Name(), ".nastool-companions-*")
		if err != nil {
			return nil, err
		}
		change.backup = filepath.Join(hold, filepath.Base(dst))
		// Preserve a link itself as a link. Volumes without hard link
		// support can still organize with a metadata-preserving copy.
		before, err := os.Lstat(dst)
		if err == nil {
			if before.Mode()&os.ModeSymlink != 0 {
				var link string
				link, err = os.Readlink(dst)
				if err == nil {
					err = os.Symlink(link, change.backup)
				}
			} else if err = os.Link(dst, change.backup); err != nil {
				err = filetransfer.Transfer(ctx, "copy", dst, change.backup)
			}
		}
		if err == nil && !sameClassicEntry(dst, before) {
			err = ErrPath
		}
		if err == nil {
			err = os.Rename(tmp, dst)
		}
		if err != nil {
			_ = os.Remove(change.backup)
			_ = os.Remove(hold)
			return nil, err
		}
	} else if err := fsutil.RenameExclusiveIn(dir, filepath.Base(tmp), filepath.Base(dst)); err != nil {
		return nil, err
	}
	return change, nil
}
