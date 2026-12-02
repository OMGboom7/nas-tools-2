package organization

import (
	"context"
	"os"
	"path/filepath"

	"github.com/0xforee/nas-tools/backend/internal/filetransfer"
)

// Check the actual remote edition under the directory lock. Two local
// organizer processes can otherwise both plan an empty slot with different extensions.
func checkRemoteEditions(ctx context.Context, q companionRequest, plan classicInstall) error {
	entries, err := filetransfer.RemoteEntries(ctx, q.Mode, filepath.Dir(q.Target))
	if err != nil {
		return err
	}
	stem := companionStem(filepath.Base(q.Target))
	for name := range entries {
		if FileKind(name) == "media" && companionStem(name) == stem && filepath.Join(filepath.Dir(q.Target), name) != plan.Previous {
			return os.ErrExist
		}
	}
	if plan.Previous != "" {
		size, exists, err := filetransfer.CompanionSize(ctx, q.Mode, plan.Previous)
		if err != nil {
			return err
		}
		if !exists {
			return os.ErrNotExist
		}
		sum, err := filetransfer.RemoteFileDigest(ctx, q.Mode, plan.Previous, size)
		if err != nil {
			return err
		}
		if sum != plan.Revision {
			return ErrState
		}
	}
	return nil
}

func installClassicRemote(ctx context.Context, q companionRequest, plan classicInstall, files []companionFile) error {
	if filetransfer.SameMountedFile(q.Source, q.Target) || filetransfer.SameMountedFile(q.Source, plan.Previous) {
		return ErrPath
	}
	rev, err := ClassicFileRevision(q.Source)
	if err != nil {
		return err
	}
	if q.Overwrite && rev != plan.SourceRevision {
		return ErrState
	}
	if err = checkRemoteEditions(ctx, q, plan); err != nil {
		return err
	}
	type uploaded struct{ source, revision string }
	var moved []uploaded
	for _, f := range files {
		dst, exists, err := f.destination(ctx, q)
		if err != nil {
			return err
		}
		if dst == "" {
			continue
		}
		v, err := ClassicFileRevision(f.source)
		if err != nil {
			return err
		}
		var previous string
		if exists {
			size, ok, err := filetransfer.CompanionSize(ctx, q.Mode, dst)
			if err != nil {
				return err
			}
			if !ok {
				return ErrState
			}
			previous, err = filetransfer.RemoteFileDigest(ctx, q.Mode, dst, size)
			if err != nil {
				return err
			}
		}
		if err = filetransfer.PublishRemoteFile(ctx, q.Mode, f.source, dst, previous); err != nil {
			return err
		}
		moved = append(moved, uploaded{f.source, v})
	}
	current, err := ClassicFileRevision(q.Source)
	if err != nil || current != rev {
		return ErrState
	}
	if err = checkRemoteEditions(ctx, q, plan); err != nil {
		return err
	}
	previous := ""
	if plan.Previous == q.Target {
		previous = plan.Revision
	}
	if err = filetransfer.PublishRemoteFile(ctx, q.Mode, q.Source, q.Target, previous); err != nil {
		return err
	}
	current, err = ClassicFileRevision(q.Source)
	if err != nil || current != rev {
		return ErrState
	}
	if plan.Previous != "" && plan.Previous != q.Target {
		if err = filetransfer.RemoveRemoteVersion(ctx, q.Mode, plan.Previous, plan.Revision); err != nil {
			return err
		}
	}
	if !MoveMode(q.Mode) {
		return nil
	}
	for _, f := range moved {
		if err = removeClassicVersion(f.source, f.revision); err != nil {
			return err
		}
	}
	return removeClassicVersion(q.Source, rev)
}
