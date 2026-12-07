//go:build linux || darwin

package organization

import (
	"context"
	"database/sql"
	"net/url"
	"path"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/fsutil"
)

// RenameMediaFile holds the writer reservation across the claim check and the
// single filesystem operation. The kernel rejects an occupied destination.
func RenameMediaFile(ctx context.Context, database string, root LibraryRoot, alias, relative, name string) error {
	if !validRelative(relative) || relative == "." || !validRelative(name) || name == "." || path.Base(name) != name {
		return ErrPath
	}
	for _, part := range strings.Split(relative+"/"+name, "/") {
		if strings.HasPrefix(strings.ToLower(part), ".nastool-") {
			return ErrPath
		}
	}
	dir, err := anchoredRoot(root.Path, root.Identity)
	if err != nil {
		return err
	}
	defer dir.Close()
	parent, leaf, err := recoveryAnchoredParent(dir, relative)
	if err != nil {
		return err
	}
	defer parent.Close()
	u := url.URL{Scheme: "file", Path: database, RawQuery: "mode=rw&_txlock=immediate&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var locations []string
	for _, base := range []string{root.Path, alias} {
		locations = append(locations, path.Join(base, relative), path.Join(base, path.Dir(relative), name))
	}
	if err := mediaRemovalClaimed(ctx, tx, locations, nil, ""); err != nil {
		return err
	}
	if err := recoveryDisposalClaims(ctx, tx, locations); err != nil {
		return err
	}
	hasJobs, err := recoveryTable(ctx, tx, "GO_ORGANIZATION_JOBS")
	if err != nil {
		return err
	}
	var owners []recoveryOwnerRecord
	if hasJobs {
		owners, err = readRecoveryOwners(ctx, tx, true)
	}
	if err != nil {
		return err
	}
nextOwner:
	for _, owner := range owners {
		for _, occupied := range append(owner.paths, owner.protected...) {
			for _, location := range locations {
				if recoveryOverlaps(occupied, location) {
					released, err := reservationReleased(ctx, tx, owner.kind, owner.id)
					if err != nil {
						return err
					}
					if !released {
						return ErrClaimed
					}
					continue nextOwner
				}
			}
		}
	}
	if _, err := recoveryLocalHeader(parent, leaf, relative); err != nil {
		return err
	}
	if leaf == name {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fsutil.RenameExclusiveIn(parent, leaf, name)
}
