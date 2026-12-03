package organization

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/filetransfer"
	"github.com/0xforee/nas-tools/backend/internal/remotestore"
)

// List the physical directory only after checking each logical ancestor through
// the request's sealed account. Missing directories are fresh slots.
func remoteEditionSiblings(ctx context.Context, c *remotestore.Client, d Definition, target string) ([]remotestore.Node, error) {
	dir := path.Dir(target)
	if dir != "." {
		parent, err := c.Entry(ctx, d.TargetRoot, dir)
		if err != nil || parent == nil {
			return nil, err
		}
		if !parent.IsDir {
			return nil, ErrState
		}
	}
	nodes, err := c.List(ctx, path.Join(d.TargetRoot, dir), false)
	if err != nil {
		return nil, err
	}
	var editions []remotestore.Node
	stem := companionStem(path.Base(target))
	for _, n := range nodes {
		if FileKind(n.Path) == "media" && strings.EqualFold(companionStem(n.Path), stem) {
			editions = append(editions, n)
		}
	}
	return editions, nil
}

func ManualRemoteEditionStatus(ctx context.Context, c *remotestore.Client, d Definition, e Entry, cover bool) (string, string, *PriorEdition, error) {
	target := e.Target
	nodes, err := remoteEditionSiblings(ctx, c, d, target)
	if err != nil {
		return target, "", nil, err
	}
	if len(nodes) == 0 {
		status, err := RemoteTargetStatus(ctx, c, d.TargetRoot, target)
		return target, status, nil, err
	}
	if len(nodes) != 1 || nodes[0].IsDir {
		return target, "conflict", nil, nil
	}
	node := nodes[0]
	old := path.Join(path.Dir(target), node.Path)
	if !cover || node.Size >= e.Size || filetransfer.SameMountedFile(path.Join(d.SourceRoot, e.Source), path.Join(d.TargetRoot, old)) {
		return target, "keep-existing", nil, nil
	}
	// The remote namespace treats case-equivalent keys as one reserved slot.
	if strings.EqualFold(old, target) {
		target = old
	}
	if companionStem(node.Path) != companionStem(path.Base(target)) {
		return target, "conflict", nil, nil
	}
	prior, err := reviewRemoteEdition(ctx, c, d, old, node)
	return target, "available", prior, err
}

func reviewRemoteEdition(ctx context.Context, c *remotestore.Client, d Definition, relative string, n remotestore.Node) (*PriorEdition, error) {
	h := sha256.New()
	w := &hashCounter{h: h}
	if err := c.Read(ctx, path.Join(d.TargetRoot, relative), n.Size, w); err != nil {
		return nil, err
	}
	after, err := c.Entry(ctx, d.TargetRoot, relative)
	if err != nil {
		return nil, err
	}
	if w.count != n.Size || after == nil || *after != n {
		return nil, ErrState
	}
	return &PriorEdition{Name: n.Path, Size: n.Size, Identity: "remote:" + Digest(n), Remote: &n, Digest: hex.EncodeToString(h.Sum(nil))}, nil
}

func verifyRemotePrevious(ctx context.Context, c *remotestore.Client, d Definition, e Entry) error {
	if !validPriorEdition(d, e) {
		return ErrState
	}
	p := e.Previous
	rel := path.Join(path.Dir(e.Target), p.Name)
	n, err := c.Entry(ctx, d.TargetRoot, rel)
	if err != nil {
		return err
	}
	if n == nil || *n != *p.Remote {
		return ErrState
	}
	if err := remoteHash(ctx, c, path.Join(d.TargetRoot, rel), p.Size, p.Digest); err != nil {
		return err
	}
	after, err := c.Entry(ctx, d.TargetRoot, rel)
	if err != nil {
		return err
	}
	if after == nil || *after != *n {
		return ErrState
	}
	return nil
}

func checkRemoteEditionSiblings(ctx context.Context, c *remotestore.Client, d Definition, e Entry) error {
	if d.Sync == nil || !d.Sync.Manual || d.Sync.Record.Rename != 1 || e.Kind != "media" || e.Disc != nil {
		return nil
	}
	nodes, err := remoteEditionSiblings(ctx, c, d, e.Target)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		if n.IsDir || n.Path != path.Base(e.Target) && (e.Previous == nil || n.Path != e.Previous.Name) {
			return ErrClaimed
		}
	}
	return nil
}

// Check before journaling intent. A later recovery can recognize new contents
// only after this precondition was observed and the intent committed.
func CheckRemotePublicationSlot(ctx context.Context, c *remotestore.Client, d Definition, e Entry) error {
	if err := checkRemoteEditionSiblings(ctx, c, d, e); err != nil {
		return err
	}
	if e.Previous != nil {
		if err := verifyRemotePrevious(ctx, c, d, e); err != nil {
			return err
		}
		if e.Previous.Name == path.Base(e.Target) {
			return nil
		}
	}
	status, err := RemoteTargetStatus(ctx, c, d.TargetRoot, e.Target)
	if err != nil {
		return err
	}
	if status != "available" {
		return ErrState
	}
	return nil
}

func publishRemoteEdition(ctx context.Context, c *remotestore.Client, d Definition, e Entry, p Proof, current func() error) error {
	old := e.Previous
	same := old.Name == path.Base(e.Target)
	dst := path.Join(d.TargetRoot, e.Target)
	staged := path.Join(d.TargetRoot, p.Remote.Stage, "files", "0")
	n, err := c.Entry(ctx, d.TargetRoot, e.Target)
	if err != nil {
		return err
	}
	switch {
	case same && old.Digest == p.Digest && n != nil && n.Size == e.Size && !n.IsDir:
		// An identical audio track already satisfies the request. Read it back
		// below without repeating a write after a lost provider response.
	case same && n != nil && *n == *old.Remote:
		if err := verifyRemotePrevious(ctx, c, d, e); err != nil {
			return err
		}
		if err := current(); err != nil {
			return err
		}
		if err := c.ReplaceReviewedCopy(ctx, staged, dst, *n); err != nil {
			return err
		}
	case !same && n == nil:
		if err := verifyRemotePrevious(ctx, c, d, e); err != nil {
			return err
		}
		if err := current(); err != nil {
			return err
		}
		if err := c.Copy(ctx, staged, dst); err != nil {
			return err
		}
	case n == nil || n.IsDir || n.Size != e.Size:
		return ErrState
	}
	if err := remoteHash(ctx, c, dst, e.Size, p.Digest); err != nil {
		return err
	}
	if !same {
		prev := path.Join(path.Dir(e.Target), old.Name)
		n, err := c.Entry(ctx, d.TargetRoot, prev)
		if err != nil {
			return err
		}
		if n != nil {
			if err := current(); err != nil {
				return err
			}
			if err := c.DeleteReviewed(ctx, path.Join(d.TargetRoot, prev), *old.Remote, old.Digest); err != nil {
				return err
			}
		}
	}
	return VerifyRemoteTarget(ctx, c, d, e, p, false)
}
