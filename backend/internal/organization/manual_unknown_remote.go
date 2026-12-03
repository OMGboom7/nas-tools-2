package organization

import (
	"context"
	"path/filepath"
	"strconv"
	"time"
)

// Classic unknown-file routing keeps the source parent name. A selected
// directory contributes its contents, without adding its own name.
func (s SyncOrigin) unknownEntryTarget(source string) (string, error) {
	if !s.Manual || s.Record.Rename != 1 || !validRelative(s.Unrecognized) || !validRelative(source) || s.Unrecognized == "." {
		return "", ErrPath
	}
	within, err := filepath.Rel(s.Scope, s.Unrecognized)
	if err != nil || !filepath.IsLocal(within) || s.SingleFile && (s.Scope != s.Unrecognized || source != s.Scope || filepath.Base(s.Record.Source) != s.Scope) {
		return "", ErrPath
	}
	name, err := filepath.Rel(s.Unrecognized, source)
	if err != nil || !filepath.IsLocal(name) {
		return "", ErrPath
	}
	if name == "." {
		name = filepath.Base(source)
	}
	parent := filepath.Base(filepath.Dir(filepath.Join(s.SourceDirectory(), s.Unrecognized)))
	if filepath.IsLocal(parent) && parent != "." {
		name = filepath.Join(parent, name)
	}
	return name, nil
}

func (s SyncOrigin) UnknownEntries(primary File) ([]Entry, error) {
	if primary.Path != s.Unrecognized {
		return nil, ErrState
	}
	entries := []Entry{}
	add := func(source, identity string, size, modified int64) error {
		name, err := s.unknownEntryTarget(source)
		if err != nil {
			return err
		}
		if time.Since(time.Unix(0, modified)) < 30*time.Second {
			return ErrState
		}
		entries = append(entries, Entry{Kind: "file", Source: source, Target: name, Identity: identity, Size: size, Modified: strconv.FormatInt(modified, 10)})
		return nil
	}
	if primary.Disc == nil {
		err := add(primary.Path, primary.Identity, primary.Size, primary.Modified)
		return entries, err
	}
	for _, n := range primary.Disc.Nodes {
		if n.Directory || ignoredSyncPath(n.Path, false) {
			continue
		}
		if err := add(filepath.Join(primary.Path, n.Path), n.Node.Identity, n.Node.Size, n.Node.Modified); err != nil {
			return nil, err
		}
	}
	return entries, nil
}

// Reserve all remaining members before a move can remove a disc marker.
// Large discs retain the ordinary per-job bound and commit their jobs together.
func (s *Store) CreateRemoteUnknownJobs(ctx context.Context, d Definition) ([]string, error) {
	if d.Sync == nil || d.Sync.Unrecognized == "" || d.Remote == nil {
		return nil, ErrState
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var ids []string
	for remaining := d.Entries; len(remaining) > 0; {
		n := min(len(remaining), 1000)
		d.Entries, remaining = remaining[:n], remaining[n:]
		id, err := createJobTx(ctx, tx, Digest(d), d)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, tx.Commit()
}
