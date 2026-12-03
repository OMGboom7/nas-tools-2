package organization

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/remotestore"
)

// DownloadMiss describes a completed recognition lookup. Destination is the
// configured unknown directory; a blank directory requests registration alone.
type DownloadMiss struct {
	NoticeLink  string   `json:"noticeLink,omitempty"`
	MappedRoot  string   `json:"mappedRoot"`
	Destination string   `json:"destination"`
	LibraryID   string   `json:"libraryId"`
	Media       []string `json:"media"`
	Preserved   []string `json:"preserved,omitempty"`
}

// UnknownFileName matches the classic tree layout for loose files and discs.
func UnknownFileName(root, media, file string) (string, error) {
	if !validRelative(media) || !validRelative(file) {
		return "", ErrPath
	}
	name, err := filepath.Rel(media, file)
	if err != nil || !filepath.IsLocal(name) {
		return "", ErrPath
	}
	if name == "." {
		name = filepath.Base(file)
	}
	parent := filepath.Base(filepath.Dir(filepath.Join(root, media)))
	if filepath.IsLocal(parent) && parent != "." {
		name = filepath.Join(parent, name)
	}
	return name, nil
}

// Validate the persisted mapping before any filesystem action or unknown-row
// insertion. The task's selected files are the only authority for transfers.
func validateDownloadMiss(d Definition) error {
	m := d.DownloadMiss
	if m == nil {
		return nil
	}
	if !filepath.IsAbs(m.MappedRoot) || filepath.Clean(m.MappedRoot) != m.MappedRoot {
		return ErrPath
	}
	monitored := d.Download != nil && !d.Download.Manual && d.Sync == nil && recoveryHex(d.Download.MonitorGeneration, 32) && d.Download.MonitorEvent == DownloadMonitorEventKey(d.Download.MonitorGeneration, d.Download.DownloaderID, d.Download.Task.ID)
	if (!monitored && ManualEditionOrigin(d) != "download-batch") || len(m.Media) == 0 || m.LibraryID == "" || d.ScraperEnabled || len(d.Retained) != 0 || d.SourceRoot != d.Download.SourceRoot || d.SourceIdentity != d.Download.SourceIdentity || d.SourceID != d.Download.SourceID {
		return ErrState
	}
	selected := map[string]File{}
	for _, f := range d.Download.Files {
		selected[f.Path] = f
	}
	names := map[string]string{}
	for _, media := range m.Media {
		if !validRelative(media) {
			return ErrPath
		}
		add := func(file string) error {
			name, err := UnknownFileName(d.SourceRoot, media, file)
			if err != nil || selected[file].Identity == "" || names[file] != "" {
				return ErrState
			}
			names[file] = name
			return nil
		}
		if disc, ok := d.Discs[media]; ok {
			for _, node := range disc.Nodes {
				if !node.Directory {
					if err := add(filepath.Join(media, node.Path)); err != nil {
						return err
					}
				}
			}
		} else if FileKind(media) != "media" {
			return ErrState
		} else if err := add(media); err != nil {
			return err
		}
	}
	for _, entry := range d.Entries {
		name := names[entry.Source]
		file := selected[entry.Source]
		if m.Destination == "" || name == "" || entry.Kind != "file" || entry.TMDBID != "" || entry.Disc != nil || entry.Previous != nil || entry.Size != file.Size || entry.Modified != strconv.FormatInt(file.Modified, 10) || entry.Identity != file.Identity || !validRelative(entry.Target) || filepath.Join(d.TargetRoot, entry.Target) != filepath.Join(m.Destination, name) {
			return ErrState
		}
		delete(names, entry.Source)
	}
	for _, file := range m.Preserved {
		if selected[file].Identity == "" {
			return ErrState
		}
		delete(names, file)
	}
	if len(names) != 0 {
		return ErrState
	}
	return nil
}

// A lease created before unknown-file handling has no reviewed destinations.
func (l DownloadMonitorLease) allowsMiss(d Definition) bool {
	m, origin := d.DownloadMiss, d.Download
	if origin == nil || m == nil || origin.MonitorGeneration != l.Generation || origin.Actor != "monitor:"+l.Actor || d.ConfigDigest != l.ConfigDigest || origin.ConfigDigest != l.Downloaders[origin.DownloaderID] {
		return false
	}
	paths, ok := l.UnknownPaths[origin.DownloaderID]
	if !ok || origin.DownloaderType == "transmission" && !l.ExclusiveLabels {
		return false
	}
	if m.Destination == "" {
		return len(paths) == 0 && len(d.Entries) == 0
	}
	return slices.Contains(paths, m.Destination) && (d.Remote == nil || m.Destination == d.TargetRoot)
}

func VerifyDownloadMiss(ctx context.Context, d Definition) error {
	if d.DownloadMiss == nil {
		return nil
	}
	if err := validateDownloadMiss(d); err != nil {
		return err
	}
	if err := retainedRoot(d.SourceRoot, d.SourceIdentity); err != nil {
		return err
	}
	files := map[string]File{}
	for _, f := range d.Download.Files {
		files[f.Path] = f
	}
	for _, name := range d.DownloadMiss.Preserved {
		want := files[name]
		got, err := SnapshotSelected(ctx, d.SourceRoot, name)
		if err != nil || got.Identity != want.Identity || got.Size != want.Size || got.Modified != want.Modified {
			return ErrState
		}
	}
	return nil
}

// Use the common selected path without trusting the downloader's display name.
func (o DownloadOrigin) LookupPath(root string) string {
	if len(o.Files) == 0 {
		return root
	}
	path := filepath.Join(root, o.Files[0].Path)
	for _, f := range o.Files[1:] {
		absolute := filepath.Join(root, f.Path)
		for path != root && absolute != path && !strings.HasPrefix(absolute, path+string(filepath.Separator)) {
			path = filepath.Dir(path)
		}
	}
	return path
}

func verifyDownloadMissRecords(ctx context.Context, r unknownReader, d Definition) error {
	if d.DownloadMiss == nil {
		return nil
	}
	for _, media := range d.DownloadMiss.Media {
		var pending bool
		if err := r.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM TRANSFER_UNKNOWN WHERE PATH=? AND STATE='N')`, filepath.Join(d.DownloadMiss.MappedRoot, media)).Scan(&pending); err != nil {
			return err
		}
		if !pending {
			return ErrState
		}
	}
	return nil
}

func (s *Store) VerifyDownloadMissRecords(ctx context.Context, d Definition) error {
	return verifyDownloadMissRecords(ctx, s.db, d)
}

// Inspect the leaf without following a library symlink. Occupied names remain
// untouched, including case-equivalent names reported by a remote provider.
func DownloadMissOccupied(ctx context.Context, root, target string, c *remotestore.Client) (bool, error) {
	if c != nil {
		return c.Existing(ctx, root, filepath.ToSlash(target))
	}
	if !validRelative(target) || target == "." {
		return false, ErrPath
	}
	r, err := OpenRoot(root)
	if err != nil {
		return false, err
	}
	defer r.Close()
	info, err := noLinks(r, filepath.Dir(target))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.IsDir() {
		return false, ErrPath
	}
	info, err = r.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
		return false, ErrPath
	}
	return true, nil
}

func (doc downloadBatchDocument) emitDownloadMiss(ctx context.Context, tx *sql.Tx) error {
	for _, d := range doc.Definitions {
		m := d.DownloadMiss
		if m == nil {
			continue
		}
		if err := verifyDownloadMissRecords(ctx, tx, d); err != nil {
			return err
		}
		path := doc.Origin.LookupPath(m.MappedRoot)
		reason := "无法识别媒体信息"
		count := len(m.Media)
		ref := "classic-transfer:" + doc.Origin.BatchID + ":-1"
		if err := bus.EmitData(ctx, tx, "transfer_fail", ref, ref, fmt.Sprintf("【%d 个文件入库失败】", count), "源路径："+path+"\n原因："+reason, map[string]any{"classic_notice": map[string]string{"Link": m.NoticeLink}}); err != nil {
			return err
		}
		return bus.PublishSignal(ctx, tx, "transfer.fail", doc.Origin.BatchID, doc.Origin.BatchID, map[string]any{"path": path, "count": count, "reason": reason})
	}
	return nil
}
