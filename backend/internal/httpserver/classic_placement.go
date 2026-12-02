package httpserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/filetransfer"
	"github.com/0xforee/nas-tools/backend/internal/organization"
)

type classicPlacementPlan struct {
	Action         string `json:"action"`
	Directory      string `json:"directory"`
	Stem           string `json:"stem"`
	Extension      string `json:"extension"`
	Target         string `json:"target"`
	Previous       string `json:"previous"`
	Revision       string `json:"revision,omitempty"`
	SourceRevision string `json:"sourceRevision,omitempty"`
}

// The scraper and history need the same stem and destination the transfer uses.
// Planning is read-only, including for an unrecognized season or episode.
func classicPlacement(ctx context.Context, layout classicTarget, q classicTargetQuery, cover bool) (classicPlacementPlan, error) {
	plan := classicPlacementPlan{Action: "create", Directory: layout.Directory, Stem: layout.File}
	if q.Source == "" {
		return plan, organization.ErrPath
	}
	ext := filepath.Ext(q.Source)
	if strings.Trim(strings.TrimSuffix(filepath.Base(q.Source), ext), ".") != "" {
		plan.Extension = ext
	}
	switch {
	case layout.Directory == "":
		plan.Action = "missing-season"
	case q.BluRay:
		plan.Target = layout.Directory
		if layout.DirectoryExists {
			plan.Action = "existing-disc"
		}
	case layout.File == "":
		plan.Action = "missing-episode"
	case !layout.FileExists:
		plan.Target = layout.File + plan.Extension
	default:
		plan.Action = "existing-file"
		plan.Previous = layout.File
		plan.Stem = strings.TrimSuffix(layout.File, filepath.Ext(layout.File))
		plan.Target = plan.Stem + plan.Extension
		if q.Softlink || !q.Manual && !cover {
			return plan, nil
		}
		if q.Remote && q.Mode != "" {
			size, exists, err := filetransfer.CompanionSize(ctx, q.Mode, plan.Previous)
			if err != nil {
				return plan, err
			}
			if !exists {
				return plan, organization.ErrState
			}
			source, err := os.Stat(q.Source)
			if err != nil {
				return plan, err
			}
			if !source.Mode().IsRegular() || !q.Manual && source.Size() <= size || filetransfer.SameMountedFile(q.Source, plan.Previous) {
				return plan, nil
			}
			if plan.Previous != plan.Target {
				_, found, err := filetransfer.CompanionSize(ctx, q.Mode, plan.Target)
				if err != nil || found {
					return plan, err
				}
			}
			plan.Revision, err = filetransfer.RemoteFileDigest(ctx, q.Mode, plan.Previous, size)
			if err != nil {
				return plan, err
			}
			plan.SourceRevision, err = organization.ClassicFileRevision(q.Source)
			if err != nil {
				return plan, err
			}
			now, err := os.Stat(q.Source)
			if err != nil || !os.SameFile(source, now) || now.Size() != source.Size() || !now.ModTime().Equal(source.ModTime()) {
				return plan, organization.ErrPath
			}
			plan.Action = "replace"
			return plan, nil
		}
		old, err := os.Stat(layout.File)
		if err != nil {
			return plan, err
		}
		source, err := os.Stat(q.Source)
		if err != nil {
			return plan, err
		}
		if os.SameFile(old, source) || !q.Manual && source.Size() <= old.Size() {
			return plan, nil
		}
		if plan.Target != plan.Previous {
			// A second edition with the incoming extension is a separate
			// occupied slot. Replacing the first must not clobber both.
			if next, err := os.Lstat(plan.Target); err == nil {
				if !os.SameFile(old, next) || !strings.EqualFold(plan.Target, plan.Previous) {
					return plan, nil
				}
				entries, err := os.ReadDir(layout.Directory)
				if err != nil {
					return plan, err
				}
				found := 0
				for _, entry := range entries {
					if strings.EqualFold(entry.Name(), filepath.Base(plan.Target)) {
						found++
					}
				}
				if found != 1 {
					return plan, nil
				}
				plan.Previous = plan.Target
			} else if !errors.Is(err, os.ErrNotExist) {
				return plan, err
			}
		}
		if !q.Remote {
			plan.Revision, err = organization.ClassicFileRevision(plan.Previous)
			if err != nil {
				return plan, err
			}
			plan.SourceRevision, err = organization.ClassicFileRevision(q.Source)
			if err != nil {
				return plan, err
			}
			now, err := os.Stat(q.Source)
			if err != nil || !os.SameFile(source, now) || now.Size() != source.Size() || !now.ModTime().Equal(source.ModTime()) {
				return plan, organization.ErrPath
			}
			current, err := os.Stat(plan.Previous)
			if err != nil || !os.SameFile(old, current) || current.Size() != old.Size() || !current.ModTime().Equal(old.ModTime()) {
				return plan, organization.ErrPath
			}
		}
		plan.Action = "replace"
	}
	return plan, nil
}
