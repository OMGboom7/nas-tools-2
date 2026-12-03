package organization

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/filetransfer"
	"github.com/0xforee/nas-tools/backend/internal/remotestore"
)

func (o *DownloadOrigin) monitored() bool {
	return o != nil && !o.Manual && recoveryHex(o.MonitorGeneration, 32) && o.MonitorEvent == DownloadMonitorEventKey(o.MonitorGeneration, o.DownloaderID, o.Task.ID)
}

// EditionWorkflow identifies the saved workflow for edition selection and explicit recovery.
func EditionWorkflow(d Definition) string {
	if d.Sync != nil && d.Sync.Manual && d.Sync.Record.Rename == 1 && d.Download == nil {
		return "manual-directory"
	}
	if d.Download == nil || d.Sync != nil {
		return ""
	}
	if d.Download.Manual && d.Download.MonitorGeneration == "" && d.Download.MonitorEvent == "" || d.Download.UseLibraryPolicy && d.Download.monitored() {
		return "download-batch"
	}
	return ""
}

func validPriorEdition(d Definition, e Entry) bool {
	p := e.Previous
	if EditionWorkflow(d) == "" {
		return false
	}
	if p == nil || !validRelative(p.Name) || p.Name != filepath.Base(p.Name) || !validRelative(e.Target) || e.Disc != nil {
		return false
	}
	if p.Identity == "" || p.Identity == e.Identity || p.Size < 0 || !recoveryHex(p.Digest, 64) {
		return false
	}
	if d.Remote != nil {
		if !remoteProfileValid(d) || p.Remote == nil || p.Remote.IsDir || p.Remote.Path != p.Name || p.Remote.Size != p.Size || p.Identity != "remote:"+Digest(*p.Remote) {
			return false
		}
	} else if p.Remote != nil || d.Mode != "copy" && d.Mode != "link" && d.Mode != "move" {
		return false
	}
	target := filepath.Base(e.Target)
	return e.Kind == "media" && p.Size < e.Size && FileKind(p.Name) == "media" && companionStem(p.Name) == companionStem(target) ||
		e.Kind == "audio" && p.Name == target && FileKind(target) == "audio"
}

// A different extension occupies the same named media slot. Do not guess
// which edition to retire if a library already contains several candidates.
func ManualEditionStatus(ctx context.Context, d Definition, e Entry, cover bool) (string, string, *PriorEdition, error) {
	target := e.Target
	status, err := TargetStatus(ctx, d.TargetRoot, e.Target)
	if err == nil && status == "blocked" && EditionWorkflow(d) == "download-batch" {
		if _, linkErr := retainedDownloadLink(ctx, d, e.Source, target); linkErr == nil {
			status = "conflict"
		}
	}
	if err != nil || status == "blocked" {
		return target, status, nil, err
	}
	root, err := OpenRoot(d.TargetRoot)
	if err != nil {
		return target, "", nil, err
	}
	defer root.Close()
	dir, err := root.Open(filepath.Dir(e.Target))
	if errors.Is(err, os.ErrNotExist) {
		return target, status, nil, nil
	}
	if err != nil {
		return target, "", nil, err
	}
	defer dir.Close()
	names, err := dir.ReadDir(-1)
	if err != nil {
		return target, "", nil, err
	}
	var name string
	linked := false
	for _, f := range names {
		if FileKind(f.Name()) != "media" || companionStem(f.Name()) != companionStem(filepath.Base(e.Target)) {
			continue
		}
		if name != "" {
			return target, "conflict", nil, nil
		}
		if f.Type()&os.ModeSymlink != 0 && EditionWorkflow(d) == "download-batch" {
			_, linkErr := retainedDownloadLink(ctx, d, e.Source, filepath.Join(filepath.Dir(target), f.Name()))
			linked = linkErr == nil
		}
		if !f.Type().IsRegular() && !linked {
			return target, "conflict", nil, nil
		}
		name = f.Name()
	}
	if name == "" {
		return target, status, nil, nil
	}
	relative := filepath.Join(filepath.Dir(e.Target), name)
	if linked || !cover || d.Mode == "softlink" {
		return relative, "keep-existing", nil, nil
	}
	f, err := SnapshotSelected(ctx, d.TargetRoot, relative)
	if err != nil {
		return target, "", nil, err
	}
	if f.Size >= e.Size || f.Identity == e.Identity {
		return relative, "keep-existing", nil, nil
	}
	// On a case-insensitive volume the requested extension can be another
	// spelling of this directory entry. Publish at its actual occupied name.
	if relative != target && status == "conflict" && strings.EqualFold(relative, target) {
		alias, err := SnapshotSelected(ctx, d.TargetRoot, target)
		if err != nil || alias.Identity != f.Identity {
			return target, "conflict", nil, err
		}
		target = relative
	}
	status, prior, err := reviewedLocalEdition(ctx, d, f)
	return target, status, prior, err
}

func ManualCompanionStatus(ctx context.Context, d Definition, e Entry, remote *remotestore.Client) (string, string, *PriorEdition, error) {
	target := e.Target
	for i := 0; i < 6; i++ {
		if i > 0 {
			ext := filepath.Ext(e.Target)
			target = fmt.Sprintf("%s(%d)%s", strings.TrimSuffix(e.Target, ext), i, ext)
		}
		if remote != nil {
			n, err := remote.Entry(ctx, d.TargetRoot, target)
			if err != nil || n == nil {
				return target, "available", nil, err
			}
			if n.IsDir {
				return target, "blocked", nil, nil
			}
			if e.Kind == "audio" {
				if filetransfer.SameMountedFile(filepath.Join(d.SourceRoot, e.Source), filepath.Join(d.TargetRoot, target)) {
					return target, "filtered", nil, nil
				}
				prior, err := reviewRemoteEdition(ctx, remote, d, target, *n)
				return target, "available", prior, err
			}
			if e.Size == n.Size {
				return target, "filtered", nil, nil
			}
			continue
		}
		status, err := TargetStatus(ctx, d.TargetRoot, target)
		if err != nil || status != "conflict" {
			return target, status, nil, err
		}
		f, err := SnapshotSelected(ctx, d.TargetRoot, target)
		if err != nil {
			return target, "blocked", nil, err
		}
		if f.Identity == e.Identity || e.Kind == "subtitle" && f.Size == e.Size {
			return target, "filtered", nil, nil
		}
		if e.Kind == "audio" {
			status, prior, err := reviewedLocalEdition(ctx, d, f)
			return target, status, prior, err
		}
	}
	return target, "conflict", nil, nil
}
