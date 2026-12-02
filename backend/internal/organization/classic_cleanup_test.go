//go:build linux || darwin || windows

package organization

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestClassicMoveCleanupThroughSelection(t *testing.T) {
	f := newDirectFixture(t, "move")
	movie := f.put(t, "Film.mkv")
	f.put(t, "extras/cover.jpg")
	f.put(t, "notes.nfo")
	q := intakeRequest{Path: f.src, Minimum: "0"}
	ctx := context.Background()
	initial, err := recognitionIntake(ctx, f.config, q)
	if err != nil || initial.Cleanup != nil {
		t.Fatal("unrequested cleanup", initial, err)
	}
	q.Cleanup = true
	initial, err = recognitionIntake(ctx, f.config, q)
	if err != nil || initial.Cleanup == nil || initial.CleanupSkipped || !initial.Success {
		t.Fatal(initial, err)
	}
	raw, err := json.Marshal(initial.Cleanup)
	if err != nil {
		t.Fatal(err)
	}
	run := func(want string) {
		t.Helper()
		var output bytes.Buffer
		if err := ClassicCleanupCommand(ctx, bytes.NewReader(raw), &output); err != nil || output.String() != want+"\n" {
			t.Fatalf("cleanup returned %q: %v", output.String(), err)
		}
	}
	run("false") // The main file still exists.
	target := filepath.Join(t.TempDir(), "kept.mkv")
	if err := os.Rename(movie, target); err != nil {
		t.Fatal(err)
	}
	run("true")
	run("false")
	if _, err := os.Stat(f.src); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
}

func TestClassicMoveCleanupRetainsNewAndChangedEntries(t *testing.T) {
	for _, name := range []string{"nested/.hidden.MKV", "a.PART", "incoming.!QB", "x.aria2", "fresh.jpg", "nested/new-dir", "replace-cover", "replaced-source", "sibling-link"} {
		t.Run(name, func(t *testing.T) {
			f := newDirectFixture(t, "move")
			movie := f.put(t, "movie.mkv")
			cover := f.put(t, "cover.jpg")
			f.put(t, "nested/keep.nfo")
			ctx := context.Background()
			s, err := scanCleanup(ctx, f.src, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(movie, filepath.Join(t.TempDir(), "movie.mkv")); err != nil {
				t.Fatal(err)
			}
			switch name {
			case "replace-cover":
				if err := os.WriteFile(cover, []byte("changed after intake"), 0600); err != nil {
					t.Fatal(err)
				}
			case "replaced-source":
				if err := os.Rename(f.src, f.src+"-original"); err != nil {
					t.Fatal(err)
				}
				f.put(t, "nested/replacement")
			case "nested/new-dir":
				if err := os.Mkdir(filepath.Join(f.src, name), 0700); err != nil {
					t.Fatal(err)
				}
			case "sibling-link":
				if err := os.Symlink(t.TempDir(), filepath.Join(f.src, name)); err != nil {
					t.Skip(err)
				}
			default:
				f.put(t, name)
			}
			if removed, err := finishCleanup(ctx, s.plan); removed || err != nil {
				t.Fatal(removed, err)
			}
			if name != "replaced-source" {
				if _, err := os.Stat(cover); err != nil {
					t.Fatal("changed selection lost original companion", err)
				}
			}
		})
	}
}

func TestClassicMoveCleanupPreservesReplacementAtRemoval(t *testing.T) {
	f := newDirectFixture(t, "move")
	source := f.put(t, "notes.nfo")
	dir, err := os.Open(f.src)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	original, _, err := cleanupIdentify(dir, "notes.nfo")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(source, source+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := cleanupRemove(dir, "notes.nfo", original); err == nil {
		t.Fatal("replacement accepted")
	}
	if b, err := os.ReadFile(source); err != nil || string(b) != "new" {
		t.Fatal("replacement was lost", string(b), err)
	}
	if entries, err := os.ReadDir(f.src); err != nil || len(entries) != 2 {
		t.Fatal(entries, err)
	}
}

func TestClassicMoveCleanupSkipsLinksWorkingDirectoryAndCanceledRequests(t *testing.T) {
	if _, err := cleanupPath("."); err == nil {
		t.Fatal("working directory accepted")
	}
	f := newDirectFixture(t, "move")
	f.put(t, "movie.mkv")
	if err := os.Symlink(t.TempDir(), filepath.Join(f.src, "outside")); err != nil {
		t.Skip(err)
	}
	result, err := recognitionIntake(context.Background(), f.config, intakeRequest{Path: f.src, Minimum: "0", Cleanup: true})
	if err != nil || !result.Success || result.Cleanup != nil || !result.CleanupSkipped {
		t.Fatal(result, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := scanCleanup(ctx, f.src, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestClassicMoveCleanupLateChildPreventsDirectoryRemoval(t *testing.T) {
	f := newDirectFixture(t, "move")
	f.put(t, "old.nfo")
	ctx := context.Background()
	initial, err := scanCleanup(ctx, f.src, nil)
	if err != nil {
		t.Fatal(err)
	}
	ready, err := scanCleanup(ctx, f.src, initial.plan)
	if err != nil {
		t.Fatal(err)
	}
	late := f.put(t, "new.mkv")
	parent, err := os.OpenRoot(filepath.Dir(f.src))
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	dir, err := parent.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := ready.remove(ctx, parent, dir, filepath.Base(f.src), "."); err == nil {
		t.Fatal("late arrival was not detected")
	}
	if _, err := os.Stat(late); err != nil {
		t.Fatal("late media lost", err)
	}
	if _, err := os.Stat(filepath.Join(f.src, "old.nfo")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected already validated item to have been cleaned", err)
	}
}
