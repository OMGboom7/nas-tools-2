//go:build darwin || linux

package organization

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

// A library soft link may be retained when it names this exact selected
// downloader file. Read only the link object inside the anchored library.
func retainedDownloadLink(ctx context.Context, d Definition, source, target string) (string, error) {
	f, err := SnapshotSelected(ctx, d.SourceRoot, source)
	if err != nil {
		return "", err
	}
	root, err := anchoredRoot(d.TargetRoot, d.TargetIdentity)
	if err != nil {
		return "", err
	}
	defer root.Close()
	parent, name, err := anchoredParent(root, target, false)
	if err != nil {
		return "", err
	}
	defer parent.Close()
	st, err := lstatAt(parent, name)
	if err != nil || st.Mode&unix.S_IFMT != unix.S_IFLNK {
		return "", ErrState
	}
	p := Proof{Identity: statIdentity(st), LinkTarget: filepath.Join(d.SourceRoot, source)}
	if err := verifyLinkObject(parent, name, p); err != nil {
		return "", err
	}
	return Digest([]string{p.Identity, p.LinkTarget, f.Identity}), nil
}

func reviewedLocalEdition(ctx context.Context, d Definition, f File) (string, *PriorEdition, error) {
	root, err := anchoredRoot(d.TargetRoot, d.TargetIdentity)
	if err != nil {
		return "", nil, err
	}
	defer root.Close()
	parent, name, err := anchoredParent(root, f.Path, false)
	if err != nil {
		return "", nil, err
	}
	defer parent.Close()
	old, err := openRegular(parent, name)
	if err != nil {
		return "", nil, err
	}
	defer old.Close()
	p := &PriorEdition{Name: name, Size: f.Size, Modified: f.Modified, Identity: f.Identity}
	snapshot := p.entry()
	info, err := old.Stat()
	if err != nil || !matches(info, snapshot) {
		return "", nil, ErrState
	}
	p.Digest, err = hashSource(ctx, old, f.Size)
	if err != nil {
		return "", nil, err
	}
	info, err = old.Stat()
	if err != nil || !matches(info, snapshot) {
		return "", nil, ErrState
	}
	return "available", p, nil
}

func (p PriorEdition) entry() Entry {
	return Entry{Size: p.Size, Modified: strconv.FormatInt(p.Modified, 10), Identity: p.Identity}
}

func priorCaptured(ctx context.Context, parent, stage *os.File, item Entry) error {
	p := item.Previous
	if err := verifyOriginal(ctx, stage, "previous", p.entry(), p.Digest); err != nil {
		return err
	}
	if p.Name != filepath.Base(item.Target) {
		if _, err := lstatAt(parent, p.Name); !errors.Is(err, unix.ENOENT) {
			return ErrClaimed
		}
	}
	// Recovery may observe both names immediately after the rename but before
	// either directory was flushed. Make this evidence durable before history.
	if err := stage.Sync(); err != nil {
		return err
	}
	return parent.Sync()
}

// Separate sync records and recovery requests can publish different extensions
// of the same title concurrently. Serialize the final slot check and publication
// on the physical parent directory. Closing parent releases the lock.
func lockManualEditionSlot(parent *os.File, d Definition, item Entry) error {
	if ManualEditionOrigin(d) == "" || d.Remote != nil || RemoteMode(d.Mode) || item.Kind != "media" || item.Disc != nil {
		return nil
	}
	if err := unix.Flock(int(parent.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return ErrBusy
		}
		return err
	}
	names, err := parent.Readdirnames(-1)
	if err != nil {
		return err
	}
	target := filepath.Base(item.Target)
	for _, name := range names {
		if FileKind(name) == "media" && companionStem(name) == companionStem(target) && name != target && (item.Previous == nil || name != item.Previous.Name) {
			return ErrClaimed
		}
	}
	return nil
}

// The immutable payload stays in the private stage. Same-name publication
// exchanges an extra payload link with the old edition. Across extensions,
// publish the new name before capturing the old one. Both operations retain
// the displaced inode until history is committed.
func publishEdition(ctx context.Context, parent, stage *os.File, item Entry, proof Proof) error {
	p := item.Previous
	name := filepath.Base(item.Target)
	pfd, sfd := int(parent.Fd()), int(stage.Fd())
	target, err := lstatAt(parent, name)
	published := err == nil && statIdentity(target) == proof.Identity
	if err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	if published {
		if _, err := lstatAt(stage, "previous"); err == nil {
			return priorCaptured(ctx, parent, stage, item)
		} else if !errors.Is(err, unix.ENOENT) {
			return err
		}
		if name == p.Name {
			return ErrState
		}
	}
	if err := verifyOriginal(ctx, parent, p.Name, p.entry(), p.Digest); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if name == p.Name {
		if err := unix.Linkat(sfd, "payload", sfd, "previous", 0); err != nil {
			if !errors.Is(err, unix.EEXIST) {
				return err
			}
			st, e := lstatAt(stage, "previous")
			if e != nil || statIdentity(st) != proof.Identity {
				return ErrState
			}
		}
		if err := swapFiles(sfd, "previous", pfd, name); err != nil {
			return modeOperationError(err)
		}
	} else {
		if !published {
			if err := unix.Linkat(sfd, "payload", pfd, name, 0); err != nil {
				return modeOperationError(err)
			}
		}
		if err := parent.Sync(); err != nil {
			return err
		}
		if err := renameNoReplace(pfd, p.Name, sfd, "previous"); err != nil {
			return modeOperationError(err)
		}
	}
	return priorCaptured(ctx, parent, stage, item)
}
