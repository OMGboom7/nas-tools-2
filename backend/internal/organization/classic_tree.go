package organization

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/filetransfer"
	"github.com/0xforee/nas-tools/backend/internal/fsutil"
)

type classicTreeRequest struct{ Kind, Source, Target, Mode string }

type classicTreeFile struct {
	source, relative, revision string
	info                       os.FileInfo
}

func ClassicTreeCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	var q classicTreeRequest
	r := &io.LimitedReader{R: in, N: 1 << 20}
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || r.N == 0 {
		return ErrState
	}
	return filetransfer.WriteResult(out, runClassicTree(ctx, path, q))
}

func classicTreeInventory(ctx context.Context, source string, directory bool) ([]classicTreeFile, error) {
	var files []classicTreeFile
	err := filepath.WalkDir(source, func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if directory && ignoredSyncPath(name, false) {
			if e.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if e.IsDir() {
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := filepath.EvalSymlinks(name)
			if err != nil {
				return err
			}
			referent, err := os.Stat(target)
			if err != nil {
				return err
			}
			if referent.IsDir() {
				if !directory {
					return ErrPath
				}
				return nil
			}
			if !referent.Mode().IsRegular() {
				return ErrPath
			}
			if directory {
				root, err := filepath.EvalSymlinks(source)
				if err != nil {
					return err
				}
				if _, err := directRelative(root, target); err != nil {
					return ErrPath
				}
			}
		} else if !info.Mode().IsRegular() {
			return ErrPath
		}
		rel := filepath.Base(source)
		if directory {
			rel, err = directRelative(source, name)
			if err != nil {
				return err
			}
		}
		rev, err := ClassicFileRevision(name)
		if err != nil {
			return err
		}
		files = append(files, classicTreeFile{name, rel, rev, info})
		return nil
	})
	return files, err
}

func checkClassicTreeSnapshot(ctx context.Context, source string, files []classicTreeFile) error {
	current, err := classicTreeInventory(ctx, source, true)
	if err != nil {
		return err
	}
	if !slices.EqualFunc(files, current, func(a, b classicTreeFile) bool { return a.relative == b.relative && a.revision == b.revision }) {
		return ErrPath
	}
	return ctx.Err()
}

func (f classicTreeFile) check() error {
	rev, err := ClassicFileRevision(f.source)
	if err != nil {
		return err
	}
	if rev != f.revision {
		return ErrPath
	}
	return nil
}

func (f classicTreeFile) stage(ctx context.Context, dir *os.File, mode string) (string, error) {
	if err := f.check(); err != nil {
		return "", err
	}
	source := f.source
	if f.info.Mode()&os.ModeSymlink != 0 && (mode == "move" || mode == "link") {
		// The referenced file may also be moved with the same tree.
		// Materialize its contents before retiring the original link.
		var err error
		source, err = filepath.EvalSymlinks(source)
		if err != nil {
			return "", err
		}
		if mode == "move" {
			mode = "copy"
		}
	}
	return createClassicStage(ctx, dir, companionRequest{Mode: mode, Source: source}, f.info)
}

func runClassicTree(ctx context.Context, configPath string, q classicTreeRequest) (result error) {
	mode, ok := SyncMode(q.Mode)
	if !ok {
		return ErrMode
	}
	q.Mode = mode
	if q.Source == "" || q.Target == "" || q.Kind != "unknown" && q.Kind != "disc" {
		return ErrPath
	}
	q.Source = filepath.Clean(q.Source)
	info, err := os.Lstat(q.Source)
	if err != nil {
		return err
	}
	directory := info.IsDir()
	disc := q.Kind == "disc"
	if disc {
		root, err := discLocation(q.Source, info)
		if err != nil {
			return err
		}
		if !directory || root != q.Source {
			return ErrPath
		}
	}
	target := filepath.Clean(q.Target)
	if !disc {
		parent := filepath.Base(filepath.Dir(q.Source))
		if parent != "." && parent != string(filepath.Separator) {
			if !filepath.IsLocal(parent) {
				return ErrPath
			}
			target = filepath.Join(target, parent)
		}
	}
	physicalSource, err := directPhysicalPath(q.Source)
	if err != nil {
		return err
	}
	if directory && filepath.Dir(physicalSource) == physicalSource {
		return ErrPath
	}
	targetKey := target
	if !RemoteMode(mode) {
		targetKey, err = directPhysicalPath(target)
		if err != nil {
			return err
		}
		leaf := targetKey
		if !directory {
			leaf = filepath.Join(leaf, filepath.Base(q.Source))
		}
		if discPathOverlap(physicalSource, leaf) {
			return ErrPath
		}
	} else {
		targetKey = strings.ReplaceAll(targetKey, `\`, "/")
		if RemoteDriver(mode) == "minio" {
			targetKey = strings.TrimPrefix(targetKey, "/")
		}
	}
	release, err := backuprestore.HoldStartup(configPath)
	if err != nil {
		return err
	}
	defer release()
	locks, err := OpenJobLocks((config.Application{Path: configPath}).UserDatabasePath())
	if err != nil {
		return err
	}
	srcKey := Digest([]string{"", recoveryPathKey(filepath.ToSlash(physicalSource))})
	dstKey := Digest([]string{RemoteDriver(mode), recoveryPathKey(filepath.ToSlash(targetKey))})
	unlock, err := locks.lockPaths(ctx, srcKey[:2], dstKey[:2])
	if err != nil {
		return err
	}
	defer unlock()
	files, err := classicTreeInventory(ctx, q.Source, directory)
	if err != nil {
		return err
	}
	if disc && len(files) == 0 {
		return ErrPath
	}
	if disc && !RemoteMode(mode) {
		return installClassicDisc(ctx, q, target, files)
	}
	if !RemoteMode(mode) {
		if err := os.MkdirAll(q.Target, 0755); err != nil {
			return err
		}
		rel, err := directRelative(q.Target, target)
		if err != nil {
			return err
		}
		if err := directAncestors(q.Target, rel, true); err != nil {
			return err
		}
	}
	var progress *classicTreeProgress
	if !disc {
		progress, err = openTreeProgress(ctx, configPath, RemoteMode(mode))
		if err != nil {
			return err
		}
		defer progress.db.Close()
	}
	var moved []classicTreeFile
	defer func() {
		if !disc || result == nil {
			result = errors.Join(result, retireClassicTree(moved))
		}
	}()
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := f.check(); err != nil {
			return err
		}
		var written bool
		dst := filepath.Join(target, f.relative)
		switch {
		case disc:
			written, err = filetransfer.CopyRemoteTreeFile(ctx, mode, f.source, dst)
			if err == nil {
				err = f.check()
			}
		case RemoteMode(mode):
			written, err = progress.remoteFile(ctx, mode, dst, f)
		default:
			written, err = installUnknownTreeFile(ctx, progress, mode, target, f)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", f.relative, err)
		}
		if !written {
			continue
		}
		if MoveMode(mode) {
			moved = append(moved, f)
		}
	}
	if disc {
		return checkClassicTreeSnapshot(ctx, q.Source, files)
	}
	return nil
}

// Remove links before the in-tree files they refer to, and never remove an
// existing source merely because the matching destination was already there.
func retireClassicTree(files []classicTreeFile) error {
	for _, links := range []bool{true, false} {
		for _, f := range files {
			if (f.info.Mode()&os.ModeSymlink != 0) == links {
				if err := removeClassicVersion(f.source, f.revision); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func installUnknownTreeFile(ctx context.Context, progress *classicTreeProgress, mode, root string, f classicTreeFile) (bool, error) {
	if err := directAncestors(root, filepath.Dir(f.relative), true); err != nil {
		return false, err
	}
	dst := filepath.Join(root, f.relative)
	if info, err := os.Lstat(dst); err == nil {
		if info.IsDir() {
			return false, ErrPath
		}
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	dir, err := os.Open(filepath.Dir(dst))
	if err != nil {
		return false, err
	}
	defer dir.Close()
	tmp, err := f.stage(ctx, dir, mode)
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp)
	installed, err := os.Lstat(tmp)
	if err != nil {
		return false, err
	}
	if err := f.check(); err != nil {
		return false, err
	}
	if err := fsutil.RenameExclusiveIn(dir, filepath.Base(tmp), filepath.Base(dst)); err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, err
	}
	if err := progress.record(ctx, f.source, ""); err != nil {
		if !sameClassicEntry(dst, installed) {
			return false, errors.Join(err, ErrPath)
		}
		return false, errors.Join(err, os.Remove(dst))
	}
	return true, nil
}

// Build the entire disc next to its final name. Readers cannot see a partial
// disc and a conflicting organizer cannot merge a second disc into this one.
func installClassicDisc(ctx context.Context, q classicTreeRequest, target string, files []classicTreeFile) error {
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return os.ErrExist
		}
		return err
	}
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	dir, err := os.Open(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	stage := filepath.Join(parent, ".nastool-disc-"+rand.Text())
	if err := os.Mkdir(stage, 0755); err != nil {
		return err
	}
	staged, err := os.Lstat(stage)
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			if current, err := os.Lstat(stage); err == nil && os.SameFile(staged, current) {
				_ = os.RemoveAll(stage)
			}
		}
	}()
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		dst := filepath.Join(stage, f.relative)
		subdir := filepath.Dir(dst)
		if err := os.MkdirAll(subdir, 0755); err != nil {
			return err
		}
		d, err := os.Open(subdir)
		if err != nil {
			return err
		}
		temp, err := f.stage(ctx, d, q.Mode)
		d.Close()
		if err != nil {
			return err
		}
		if err := os.Rename(temp, dst); err != nil {
			return err
		}
	}
	if err := checkClassicTreeSnapshot(ctx, q.Source, files); err != nil {
		return err
	}
	if err := fsutil.RenameExclusiveIn(dir, filepath.Base(stage), filepath.Base(target)); err != nil {
		return err
	}
	published = true
	if q.Mode == "move" {
		return retireClassicTree(files)
	}
	return nil
}
