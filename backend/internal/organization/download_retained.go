package organization

import (
	"context"
	"os"
	"path/filepath"
	"sort"

	"github.com/0xforee/nas-tools/backend/internal/remotestore"
)

// RetainedDownload records a read-only disposition. Its files never become
// publication entries or source-removal candidates.
type RetainedDownload struct {
	Media       string   `json:"media"`
	Target      string   `json:"target"`
	Disc        bool     `json:"disc,omitempty"`
	TargetProof string   `json:"targetProof"`
	Files       []string `json:"files"`
}

func retainedRoot(path, identity string) error {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() || Identity(info) != identity {
		return ErrState
	}
	return nil
}

func RetainedTargetProof(ctx context.Context, d Definition, source, target string, disc bool, c *remotestore.Client) (string, error) {
	if !validRelative(target) || target == "." {
		return "", ErrPath
	}
	if c != nil {
		if d.Remote == nil || c.Binding() != *d.Remote {
			return "", ErrState
		}
		n, err := c.Entry(ctx, d.TargetRoot, target)
		if err != nil {
			return "", err
		}
		if n == nil || n.IsDir != disc {
			return "", ErrState
		}
		if disc {
			nodes, err := c.List(ctx, filepath.Join(d.TargetRoot, target), true)
			if err != nil {
				return "", err
			}
			sort.Slice(nodes, func(i, j int) bool { return nodes[i].Path < nodes[j].Path })
			return Digest(struct {
				Root     remotestore.Node
				Children []remotestore.Node
			}{*n, nodes}), nil
		}
		edition, err := reviewRemoteEdition(ctx, c, d, target, *n)
		if err != nil {
			return "", err
		}
		return Digest(edition), nil
	}
	if err := retainedRoot(d.TargetRoot, d.TargetIdentity); err != nil {
		return "", err
	}
	if disc {
		m, err := readDirectoryManifest(ctx, d.TargetRoot, target)
		if err != nil {
			return "", err
		}
		info, _ := m.Summary()
		return info.Fingerprint, nil
	}
	f, err := SnapshotSelected(ctx, d.TargetRoot, target)
	if err != nil {
		return retainedDownloadLink(ctx, d, source, target)
	}
	_, p, err := reviewedLocalEdition(ctx, d, f)
	if err != nil {
		return "", err
	}
	return Digest(p), nil
}

func validateRetainedDownload(d Definition) error {
	if d.DownloadMiss != nil {
		return validateDownloadMiss(d)
	}
	if len(d.Retained) == 0 {
		if len(d.Entries) == 0 {
			return ErrState
		}
		return nil
	}
	if ManualEditionOrigin(d) != "download-batch" || !SupportedMode(d.Mode) || RemoteMode(d.Mode) != (d.Remote != nil) || d.Remote != nil && !remoteProfileValid(d) {
		return ErrState
	}
	if d.SourceRoot != d.Download.SourceRoot || d.SourceIdentity != d.Download.SourceIdentity || d.SourceID != d.Download.SourceID {
		return ErrState
	}
	for _, k := range d.Retained {
		if !validRelative(k.Media) || !validRelative(k.Target) || k.Target == "." || !recoveryHex(k.TargetProof, 64) || len(k.Files) == 0 {
			return ErrState
		}
		if k.Disc {
			m, ok := d.Discs[k.Media]
			if !ok {
				return ErrState
			}
			var files []string
			for _, n := range m.Nodes {
				if !n.Directory {
					files = append(files, filepath.Join(k.Media, n.Path))
				}
			}
			if Digest(files) != Digest(k.Files) {
				return ErrState
			}
		} else if k.Files[0] != k.Media || FileKind(k.Media) != "media" {
			return ErrState
		}
	}
	return nil
}

// Before accepting a task with a keep disposition, account for every selected
// file exactly once across all target libraries, including explicitly omitted
// files. In particular an empty list of transfer jobs cannot imply success.
func (doc downloadBatchDocument) verifyRetainedCoverage() error {
	hasRetained := false
	for _, d := range doc.Definitions {
		hasRetained = hasRetained || len(d.Retained) > 0 || d.DownloadMiss != nil
	}
	if !hasRetained {
		return nil
	}
	count := map[string]int{}
	for _, d := range doc.Definitions {
		if d.DownloadMiss != nil {
			for _, file := range d.DownloadMiss.Preserved {
				count[file]++
			}
		}
		for _, keep := range d.Retained {
			for _, file := range keep.Files {
				count[file]++
			}
		}
		for _, entry := range d.Entries {
			if entry.Disc == nil {
				count[entry.Source]++
				continue
			}
			for _, n := range d.Discs[entry.Source].Nodes {
				if !n.Directory {
					count[filepath.Join(entry.Source, n.Path)]++
				}
			}
		}
	}
	for _, file := range doc.Omitted {
		count[file.Path]++
	}
	for _, file := range doc.Origin.Files {
		if count[file.Path] != 1 {
			return ErrState
		}
		delete(count, file.Path)
	}
	if len(count) != 0 {
		return ErrState
	}
	return nil
}

func VerifyRetainedDownload(ctx context.Context, d Definition) error {
	if len(d.Retained) == 0 {
		return nil
	}
	if err := validateRetainedDownload(d); err != nil {
		return err
	}
	if err := retainedRoot(d.SourceRoot, d.SourceIdentity); err != nil {
		return err
	}
	var c *remotestore.Client
	var err error
	if d.Remote != nil {
		c, err = remoteClient(ctx, d)
		if err != nil {
			return err
		}
	}
	files := map[string]File{}
	for _, file := range d.Download.Files {
		files[file.Path] = file
	}
	for _, keep := range d.Retained {
		for _, name := range keep.Files {
			want := files[name]
			f, err := SnapshotSelected(ctx, d.SourceRoot, name)
			if err != nil || f.Identity != want.Identity || f.Size != want.Size || f.Modified != want.Modified {
				return ErrState
			}
		}
		if keep.Disc {
			now, err := readDiscManifest(ctx, d.SourceRoot, keep.Media)
			if err != nil {
				return err
			}
			previous, _ := d.Discs[keep.Media].Summary()
			current, _ := now.Summary()
			if current.Fingerprint != previous.Fingerprint {
				return ErrState
			}
		} else {
			// A second edition appearing under another extension makes the
			// original single-slot routing decision ambiguous.
			entry := Entry{Source: keep.Media, Target: keep.Target}
			var path, status string
			if c == nil {
				path, status, _, err = ManualEditionStatus(ctx, d, entry, false)
			} else {
				path, status, _, err = ManualRemoteEditionStatus(ctx, c, d, entry, false)
			}
			if err != nil || status != "keep-existing" || path != keep.Target {
				return ErrState
			}
		}
		proof, err := RetainedTargetProof(ctx, d, keep.Media, keep.Target, keep.Disc, c)
		if err != nil || proof != keep.TargetProof {
			return ErrState
		}
	}
	return nil
}
