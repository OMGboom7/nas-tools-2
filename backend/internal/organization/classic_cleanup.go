package organization

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// The selection process records the directory before the organizer moves any files.
// Only unchanged residual entries from this selection are eligible for removal.
type cleanupEntry struct {
	ID        string `json:"id"`
	Directory bool   `json:"directory,omitempty"`
	Size      int64  `json:"size,omitempty"`
	Modified  int64  `json:"modified,omitempty"`
}

type cleanupPlan struct {
	Path    string                  `json:"path"`
	Parent  string                  `json:"parent"`
	Mount   string                  `json:"mount"`
	Entries map[string]cleanupEntry `json:"entries"`
}

var errKeepSource = errors.New("源目录内容已变化或包含须保留的文件")

func cleanupPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", err
	}
	abs = filepath.Join(parent, filepath.Base(abs))
	// The volume root and the working directory or its parents cannot be a release folder.
	if filepath.Dir(abs) == abs || filepath.Base(abs) == "." {
		return "", errKeepSource
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(abs, cwd)
	if err == nil && (rel == "." || filepath.IsLocal(rel)) {
		return "", errKeepSource
	}
	return abs, nil
}

func keepMedia(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return FileKind(name) == "media" || ext == ".!qb" || ext == ".part" || ext == ".aria2"
}

type cleanupScan struct {
	plan     *cleanupPlan
	before   *cleanupPlan
	children map[string][]string
	visited  int
}

func (s *cleanupScan) walk(ctx context.Context, parent *os.Root, dir *os.File, name, rel string, depth int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.visited++
	if depth > 64 || s.visited > 20000 {
		return ErrLimit
	}
	entry, mount, err := cleanupIdentify(dir, name)
	if err != nil {
		return err
	}
	if mount != s.plan.Mount || strings.HasPrefix(name, ".nastool-") {
		return errKeepSource
	}
	if !entry.Directory && keepMedia(name) {
		if s.before != nil {
			return errKeepSource
		}
		return nil
	}
	if s.before != nil && s.before.Entries[rel] != entry {
		return errKeepSource
	}
	s.plan.Entries[rel] = entry
	if entry.Directory {
		child, err := parent.OpenRoot(name)
		if err != nil {
			return err
		}
		defer child.Close()
		file, err := child.Open(".")
		if err != nil {
			return err
		}
		defer file.Close()
		opened, m, err := cleanupIdentify(file, ".")
		if err != nil {
			return err
		}
		if opened != entry || m != mount {
			return errKeepSource
		}
		for {
			batch, readErr := file.ReadDir(128)
			if readErr != nil && readErr != io.EOF {
				return readErr
			}
			for _, item := range batch {
				if err := s.walk(ctx, child, file, item.Name(), filepath.Join(rel, item.Name()), depth+1); err != nil {
					return err
				}
			}
			if readErr == io.EOF {
				break
			}
		}
	}
	if rel != "." {
		p := filepath.Dir(rel)
		s.children[p] = append(s.children[p], name)
	}
	return nil
}

func scanCleanup(ctx context.Context, path string, before *cleanupPlan) (*cleanupScan, error) {
	p, err := cleanupPath(path)
	if err != nil {
		return nil, err
	}
	parent, err := os.OpenRoot(filepath.Dir(p))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	dir, err := parent.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	node, mount, err := cleanupIdentify(dir, ".")
	if err != nil {
		return nil, err
	}
	plan := &cleanupPlan{Path: p, Parent: node.ID, Mount: mount, Entries: map[string]cleanupEntry{}}
	if before != nil && (p != before.Path || node.ID != before.Parent || mount != before.Mount) {
		return nil, errKeepSource
	}
	scan := &cleanupScan{plan: plan, before: before, children: map[string][]string{}}
	if err := scan.walk(ctx, parent, dir, filepath.Base(p), ".", 0); err != nil {
		return nil, err
	}
	if !plan.Entries["."].Directory {
		return nil, errKeepSource
	}
	return scan, nil
}

// Reopen and validate every ancestor against the selection before removing a single name.
// Using nonrecursive removal also preserves late arrivals in a previously empty folder.
func (s *cleanupScan) remove(ctx context.Context, parent *os.Root, dir *os.File, name, rel string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entry, mount, err := cleanupIdentify(dir, name)
	if err != nil {
		return err
	}
	if entry != s.plan.Entries[rel] || mount != s.plan.Mount {
		return errKeepSource
	}
	if entry.Directory {
		if err := s.removeChildren(ctx, parent, name, rel, entry); err != nil {
			return err
		}
		current, m, err := cleanupIdentify(dir, name)
		if err != nil {
			return err
		}
		if current != entry || m != mount {
			return errKeepSource
		}
	}
	return cleanupRemove(dir, name, entry)
}

func (s *cleanupScan) removeChildren(ctx context.Context, parent *os.Root, name, rel string, entry cleanupEntry) error {
	child, err := parent.OpenRoot(name)
	if err != nil {
		return err
	}
	defer child.Close()
	dir, err := child.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	opened, m, err := cleanupIdentify(dir, ".")
	if err != nil {
		return err
	}
	if opened != entry || m != s.plan.Mount {
		return errKeepSource
	}
	for _, name := range s.children[rel] {
		if err := s.remove(ctx, child, dir, name, filepath.Join(rel, name)); err != nil {
			return err
		}
	}
	return nil
}

func finishCleanup(ctx context.Context, plan *cleanupPlan) (bool, error) {
	if plan == nil || !plan.Entries["."].Directory {
		return false, ErrPath
	}
	s, err := scanCleanup(ctx, plan.Path, plan)
	if errors.Is(err, errKeepSource) || errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	parent, err := os.OpenRoot(filepath.Dir(plan.Path))
	if err != nil {
		return false, err
	}
	defer parent.Close()
	dir, err := parent.Open(".")
	if err != nil {
		return false, err
	}
	defer dir.Close()
	node, m, err := cleanupIdentify(dir, ".")
	if err != nil {
		return false, err
	}
	if node.ID != plan.Parent || m != plan.Mount {
		return false, nil
	}
	if err := s.remove(ctx, parent, dir, filepath.Base(plan.Path), "."); err != nil {
		return false, err
	}
	return true, nil
}

func ClassicCleanupCommand(ctx context.Context, in io.Reader, out io.Writer) error {
	input := &io.LimitedReader{R: in, N: 16 << 20}
	d := json.NewDecoder(input)
	d.DisallowUnknownFields()
	var plan cleanupPlan
	if d.Decode(&plan) != nil || d.Decode(new(any)) != io.EOF || input.N == 0 {
		return ErrPath
	}
	removed, err := finishCleanup(ctx, &plan)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(removed)
}
