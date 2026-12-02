package organization

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/transferhistory"
)

// Each old sync scope is a loose file or a top-level folder. Keep that scope
// for history lookup and move cleanup even when it contains nested releases.
func VisitManualReleases(ctx context.Context, configPath, scope string, move bool, visit func(string) (bool, error)) error {
	selection, err := recognitionIntake(ctx, configPath, intakeRequest{Path: scope, Monitor: true, Cleanup: move})
	if err != nil {
		return err
	}
	completed := false
	var first error
	for _, file := range selection.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		ok, err := visit(file)
		if err != nil && first == nil {
			first = err
		}
		completed = completed || ok
	}
	if first == nil && completed && selection.Cleanup != nil {
		_, first = finishCleanup(ctx, selection.Cleanup)
	}
	return first
}

// ScanRelease binds one primary and its unambiguous neighboring sidecars.
// Looking up a single top-level file must not import any other primary.
func ScanRelease(ctx context.Context, base, selected string) (ScanResult, error) {
	result, err := Scan(ctx, base, selected)
	if err != nil {
		return result, err
	}
	if len(result.Files) != 1 || result.Files[0].Kind != "media" || result.Files[0].Path != selected {
		return ScanResult{}, ErrPath
	}
	if result.Files[0].Disc != nil {
		return result, nil
	}
	root, err := OpenRoot(base)
	if err != nil {
		return ScanResult{}, err
	}
	defer root.Close()
	parent := filepath.Dir(selected)
	dir, err := root.Open(parent)
	if err != nil {
		return ScanResult{}, err
	}
	defer dir.Close()
	names, err := dir.ReadDir(-1)
	if err != nil {
		return ScanResult{}, err
	}
	sort.Slice(names, func(i, j int) bool { return names[i].Name() < names[j].Name() })
	stem := companionStem(filepath.Base(selected))
	owners := map[string]int{}
	for _, e := range names {
		if e.Type().IsRegular() && FileKind(e.Name()) == "media" {
			owners[companionStem(e.Name())]++
		}
	}
	for _, e := range names {
		if err := ctx.Err(); err != nil {
			return ScanResult{}, err
		}
		name := e.Name()
		kind := FileKind(name)
		if !e.Type().IsRegular() || kind == "" || kind == "media" || !strings.HasPrefix(name, stem+".") {
			continue
		}
		// A second edition whose stem is also a prefix could own the same sidecar.
		matches := 0
		for part := companionStem(name); part != ""; {
			matches += owners[part]
			i := strings.LastIndexByte(part, '.')
			if i < 0 {
				break
			}
			part = part[:i]
		}
		if matches != 1 {
			return ScanResult{}, ErrClaimed
		}
		path := filepath.Join(parent, name)
		f, err := SnapshotSelected(ctx, base, path)
		if err != nil {
			return ScanResult{}, err
		}
		f.Kind = kind
		result.Files = append(result.Files, f)
	}
	return result, nil
}

// Recheck the saved selection in the same transaction as the unknown row.
func (s *Store) RecordManualUnknown(ctx context.Context, d Definition, file string) error {
	if d.Sync == nil || !d.Sync.Manual || !validRelative(file) {
		return ErrState
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifySyncRecord(ctx, tx, d); err != nil {
		return err
	}
	if err = transferhistory.RecordUnknownTx(ctx, tx, filepath.Join(d.Sync.SourceDirectory(), file), d.Sync.Record.Dest, ModeLabel(d.Mode)); err != nil {
		return err
	}
	return tx.Commit()
}

func TransferManualUnknown(ctx context.Context, path, source, target, mode string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return ErrPath
	}
	if target == "" {
		return nil
	}
	return runClassicTree(ctx, path, classicTreeRequest{Kind: "unknown", Source: source, Target: target, Mode: mode})
}
