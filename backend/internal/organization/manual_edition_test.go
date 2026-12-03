//go:build darwin || linux

package organization

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func editionFixture(t *testing.T, previous string) (Definition, Entry, string) {
	t.Helper()
	d, e := copyFixture(t)
	d.Sync = &SyncOrigin{Manual: true, Record: SyncRecord{Rename: 1}}
	path := filepath.Join(d.TargetRoot, filepath.Dir(e.Target), previous)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	target, status, prior, err := ManualEditionStatus(t.Context(), d, e, true)
	if err != nil || status != "available" || prior == nil || prior.Name != previous {
		t.Fatal(status, prior, err)
	}
	e.Target, e.Previous = target, prior
	return d, e, path
}

func TestManualEditionPreparedRecovery(t *testing.T) {
	for _, previous := range []string{"Movie.mkv", "Movie.mp4", "Movie.MKV"} {
		t.Run(previous, func(t *testing.T) {
			d, e, old := editionFixture(t, previous)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p, err := Transfer(ctx, d, e, TempName("edition", 0), func(Proof) error { cancel(); return nil })
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			target := filepath.Join(d.TargetRoot, e.Target)
			stage := filepath.Join(filepath.Dir(old), p.Temp)
			assertMoveBytes(t, old, "old")
			// Exercise each recoverable midpoint between filesystem operations.
			prelinked := filepath.Join(stage, "previous")
			if previous != filepath.Base(target) {
				prelinked = target
			}
			if err := os.Link(filepath.Join(stage, "payload"), prelinked); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := PublishPrepared(t.Context(), d, e, p, func() error { return nil }); err != nil {
					t.Fatal(err)
				}
			}
			if err := VerifyPublished(t.Context(), d, e, p); err != nil {
				t.Fatal(err)
			}
			assertMoveBytes(t, target, "original")
			assertMoveBytes(t, filepath.Join(stage, "previous"), "old")
			if old != target {
				assertMoveAbsent(t, old)
			}
			if err := Cleanup(d, e, p); err != nil {
				t.Fatal(err)
			}
			assertMoveAbsent(t, stage)
			assertMoveBytes(t, filepath.Join(d.SourceRoot, e.Source), "original")
		})
	}
}

func TestManualEditionRefusesChangedOldFile(t *testing.T) {
	d, e, old := editionFixture(t, "Movie.mp4")
	p, err := Transfer(t.Context(), d, e, TempName("edition", 0), func(Proof) error {
		if err := os.WriteFile(old, []byte("new"), 0600); err != nil {
			t.Fatal(err)
		}
		saved := time.Unix(0, e.Previous.Modified)
		return os.Chtimes(old, saved, saved)
	})
	if err == nil || p.Identity == "" {
		t.Fatal(p, err)
	}
	if err := PublishPrepared(t.Context(), d, e, p, func() error { return nil }); err == nil {
		t.Fatal("published after reviewed content changed")
	}
	assertMoveAbsent(t, filepath.Join(d.TargetRoot, e.Target))
	assertMoveBytes(t, old, "new")
	assertMoveBytes(t, filepath.Join(d.SourceRoot, e.Source), "original")
}

func TestManualEditionRefusesUnplannedSibling(t *testing.T) {
	d, e := copyFixture(t)
	d.Sync = &SyncOrigin{Manual: true, Record: SyncRecord{Rename: 1}}
	other := filepath.Join(d.TargetRoot, filepath.Dir(e.Target), "Movie.mp4")
	_, err := Transfer(t.Context(), d, e, TempName("late", 0), func(Proof) error {
		return os.WriteFile(other, []byte("late"), 0600)
	})
	if !errors.Is(err, ErrClaimed) {
		t.Fatal(err)
	}
	assertMoveAbsent(t, filepath.Join(d.TargetRoot, e.Target))
	assertMoveBytes(t, other, "late")
}
