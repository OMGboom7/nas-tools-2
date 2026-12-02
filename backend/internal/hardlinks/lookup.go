// Package hardlinks inspects NAS file names without reading or changing their contents.
package hardlinks

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

type Pair struct {
	Source, Destination string
	Locating            bool
}
type Match struct {
	Root, Peer, Direction string
	Locating              bool
}
type Link struct {
	File      string `json:"file"`
	Name      string `json:"filename"`
	Directory string `json:"filepath"`
}

func inside(root, path string, self bool) bool {
	if root == "" || !filepath.IsAbs(root) || !filepath.IsAbs(path) {
		return false
	}
	rel, e := filepath.Rel(root, path)
	return e == nil && (self || rel != ".") && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (p Pair) match(path string, directory bool) (Match, bool) {
	if inside(p.Source, path, directory) {
		return Match{p.Source, p.Destination, "→", p.Locating}, true
	}
	if inside(p.Destination, path, directory) {
		return Match{p.Destination, p.Source, "←", p.Locating}, true
	}
	return Match{}, false
}

func MatchPair(pairs []Pair, path string, directory bool) (Match, bool) {
	for _, p := range pairs {
		if m, ok := p.match(path, directory); ok {
			return m, true
		}
	}
	return Match{}, false
}

// The classic directory tree highlights the exact root in preference to an enclosing rule.
func DirectoryMarker(pairs []Pair, path string) (Match, bool) {
	var enclosing Match
	for _, p := range pairs {
		if m, ok := p.match(path, true); ok {
			enclosing = m
			if rel, err := filepath.Rel(m.Root, path); err == nil && rel == "." {
				return m, true
			}
		}
	}
	return enclosing, false
}

func Label(path string) string {
	parts := strings.Split(filepath.ToSlash(path), "/")
	if len(parts) <= 4 {
		return path
	}
	name := []rune(parts[len(parts)-1])
	if len(name) > 40 {
		name = append(append(append([]rune{}, name[:18]...), '.', '.', '.'), name[len(name)-19:]...)
	}
	return filepath.ToSlash(filepath.Join("...", parts[len(parts)-3], parts[len(parts)-2], string(name)))
}

type target struct {
	path string
	info os.FileInfo
}

func input(path, scope string) (target, error) {
	if !filepath.IsAbs(path) {
		return target{}, errors.New("请选择绝对文件路径")
	}
	path = filepath.Clean(path)
	var info os.FileInfo
	var err error
	if scope != "" {
		if !inside(scope, path, false) {
			return target{}, fs.ErrPermission
		}
		root, e := os.OpenRoot(scope)
		if e != nil {
			return target{}, e
		}
		defer root.Close()
		rel, e := filepath.Rel(scope, path)
		if e != nil {
			return target{}, e
		}
		info, err = root.Stat(rel)
	} else {
		info, err = os.Stat(path)
	}
	if err != nil {
		return target{}, err
	}
	if !info.Mode().IsRegular() {
		return target{}, errors.New("请选择普通文件")
	}
	return target{path, info}, nil
}

func link(path string) Link {
	return Link{filepath.ToSlash(path), filepath.Base(path), filepath.ToSlash(filepath.Dir(path))}
}
func samePath(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	nameA, nameB := filepath.Base(a), filepath.Base(b)
	if !strings.EqualFold(nameA, nameB) {
		return false
	}
	left, e := os.Stat(filepath.Dir(a))
	if e != nil {
		return false
	}
	right, e := os.Stat(filepath.Dir(b))
	if e != nil || !os.SameFile(left, right) {
		return false
	}
	if nameA == nameB {
		return true
	}
	// A case-insensitive filesystem may accept two spellings of one entry.
	entries, e := os.ReadDir(filepath.Dir(b))
	if e != nil {
		return false
	}
	var hasA, hasB bool
	for _, entry := range entries {
		hasA = hasA || entry.Name() == nameA
		hasB = hasB || entry.Name() == nameB
	}
	return !hasA || !hasB
}

// Find returns one result per input path. Duplicate base names remain distinct.
func Find(ctx context.Context, files []string, directory, scope string) ([][]Link, error) {
	targets := make([]target, len(files))
	for i, path := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		t, err := input(path, scope)
		if err != nil {
			return nil, err
		}
		targets[i] = t
	}
	if len(targets) == 0 {
		return [][]Link{}, nil
	}
	if directory == "" {
		if scope == "" {
			return defaultSearch(ctx, targets)
		}
		directory = filepath.Dir(targets[0].path)
	}
	return scanDirectory(ctx, targets, directory)
}

func scanDirectory(ctx context.Context, targets []target, directory string) ([][]Link, error) {
	results := make([][]Link, len(targets))
	byIdentity := map[[2]uint64][]int{}
	for i, t := range targets {
		results[i] = []Link{}
		key := identity(t.info)
		byIdentity[key] = append(byIdentity[key], i)
	}
	if !filepath.IsAbs(directory) {
		return nil, errors.New("请选择绝对搜索目录")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			if name != "." && (errors.Is(walkErr, fs.ErrNotExist) || errors.Is(walkErr, fs.ErrPermission)) {
				return nil
			}
			return walkErr
		}
		if runtime.GOOS == "windows" && d.IsDir() && strings.EqualFold(d.Name(), "$RECYCLE.BIN") {
			return fs.SkipDir
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, e := d.Info()
		if errors.Is(e, fs.ErrNotExist) {
			return nil
		}
		if e != nil {
			return e
		}
		path := filepath.Join(directory, filepath.FromSlash(name))
		for _, i := range byIdentity[identity(info)] {
			t := targets[i]
			if os.SameFile(t.info, info) && !samePath(t.path, path) {
				results[i] = append(results[i], link(path))
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, list := range results {
		sort.Slice(list, func(i, j int) bool { return list[i].File < list[j].File })
	}
	return results, nil
}
