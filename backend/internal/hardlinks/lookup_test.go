package hardlinks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFindRealLinksAndSeparateInputs(t *testing.T) {
	base := t.TempDir()
	src, dst, other := filepath.Join(base, "incoming"), filepath.Join(base, "library"), filepath.Join(base, "other")
	for _, p := range []string{src, dst, other} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	original := filepath.Join(src, "film.mkv")
	copyFile := filepath.Join(other, "film.mkv")
	also := filepath.Join(dst, "copy.mkv")
	for _, p := range []string{original, copyFile, also} {
		if err := os.WriteFile(p, []byte("same content"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(dst, "电影.mkv")
	if err := os.Link(original, target); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(original, filepath.Join(dst, "shortcut")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(other, filepath.Join(src, "outside")); err != nil {
			t.Fatal(err)
		}
		if _, err := Find(t.Context(), []string{filepath.Join(src, "outside", "film.mkv")}, dst, src); err == nil {
			t.Fatal("source escaped configured root")
		}
		alias := filepath.Join(base, "alias")
		if err := os.Symlink(src, alias); err != nil {
			t.Fatal(err)
		}
		if out, err := Find(t.Context(), []string{original}, alias, src); err != nil || len(out[0]) != 0 {
			t.Fatal(out, err)
		}
	}
	got, err := Find(t.Context(), []string{original, copyFile}, dst, "")
	if err != nil || len(got) != 2 || len(got[0]) != 1 || got[0][0].File != filepath.ToSlash(target) || len(got[1]) != 0 {
		t.Fatal(got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Find(ctx, []string{original}, dst, src); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestPairOrderAndDirectoryTree(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "child")
	dest := filepath.Join(root, "sibling")
	pairs := []Pair{{root, "", true}, {inside, dest, false}}
	m, ok := MatchPair(pairs, inside, true)
	if !ok || m.Root != root || !m.Locating || m.Peer != "" {
		t.Fatal(m)
	}
	m, exact := DirectoryMarker(pairs, inside)
	if !exact || m.Root != inside || m.Direction != "→" {
		t.Fatal(m)
	}
	if _, ok := MatchPair(pairs, root+"-copy", true); ok {
		t.Fatal("matched prefix of directory")
	}
	m, ok = MatchPair(pairs[1:], filepath.Join(dest, "subdir"), true)
	if !ok || m.Direction != "←" || m.Peer != inside {
		t.Fatal(m)
	}
	name := strings.Repeat("长", 41)
	p := filepath.Join(root, "first", "second", name)
	want := ".../first/second/" + strings.Repeat("长", 18) + "..." + strings.Repeat("长", 19)
	if Label(p) != want {
		t.Fatal(Label(p), want)
	}
}
