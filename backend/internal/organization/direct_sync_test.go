package organization

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/transfercache"
)

type directFixture struct {
	config, src, dst string
	db               *sql.DB
}

func newDirectFixture(t *testing.T, mode string) directFixture {
	t.Helper()
	root := t.TempDir()
	f := directFixture{config: filepath.Join(root, "config.yaml"), src: filepath.Join(root, "src"), dst: filepath.Join(root, "library")}
	if err := os.WriteFile(f.config, []byte("media:\n  ignored_files: '^skip'\n  ignored_paths: '/extras$'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.src, 0755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "user.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f.db = db
	_, err = db.Exec(`CREATE TABLE CONFIG_SYNC_PATHS(ID INTEGER PRIMARY KEY,SOURCE,DEST,UNKNOWN,MODE,COMPATIBILITY,RENAME,ENABLED,NOTE,LOCATING);
	CREATE TABLE SYNC_HISTORY(ID INTEGER PRIMARY KEY,PATH TEXT,SRC TEXT,DEST TEXT)`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,DEST,MODE,RENAME,ENABLED) VALUES(1,?,?,?,0,1)", f.src, f.dst, mode); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f directFixture) put(t *testing.T, rel string) string {
	t.Helper()
	path := filepath.Join(f.src, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(rel), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}
func (f directFixture) run(ctx context.Context, ids any) error {
	raw, _ := json.Marshal(map[string]any{"ids": ids})
	return ManualSyncRunCommand(ctx, f.config, bytes.NewReader(raw), io.Discard)
}
func (f directFixture) event(ctx context.Context, path string) error {
	b, _ := json.Marshal(map[string]any{"id": 1, "path": path})
	return DirectSyncEventCommand(ctx, f.config, bytes.NewReader(b))
}
func (f directFixture) count(t *testing.T, query string, want int) {
	t.Helper()
	var got int
	if err := f.db.QueryRow(query).Scan(&got); err != nil || got != want {
		t.Fatalf("%s = %d, want %d: %v", query, got, want, err)
	}
}

func TestClassicDirectSyncModesAndScope(t *testing.T) {
	for _, mode := range []string{"copy", "link", "softlink", "move"} {
		t.Run(mode, func(t *testing.T) {
			if runtime.GOOS == "windows" && mode == "softlink" {
				t.Skip("symlink privileges required")
			}
			f := newDirectFixture(t, mode)
			source := f.put(t, "Show/Season 1/A.mkv")
			for _, name := range []string{"skip.txt", "extras/a.mp4", ".hidden/z.mkv", "partial.!QB"} {
				f.put(t, name)
			}
			if err := f.run(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(f.dst, "Show", "Season 1", "A.mkv")
			data, err := os.ReadFile(target)
			if err != nil || string(data) != "Show/Season 1/A.mkv" {
				t.Fatal(string(data), err)
			}
			if mode == "move" {
				if _, err := os.Lstat(source); !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			}
			if mode == "link" {
				a, _ := os.Stat(source)
				b, _ := os.Stat(target)
				if !os.SameFile(a, b) {
					t.Fatal("not linked")
				}
			}
			if mode == "softlink" {
				if v, err := os.Readlink(target); err != nil || v != source {
					t.Fatal(v, err)
				}
			}
			if err := f.event(t.Context(), source); err != nil {
				t.Fatal(err)
			}
			f.count(t, "SELECT COUNT(*) FROM SYNC_HISTORY", 1)
			f.count(t, "SELECT COUNT(*) FROM GO_DIRECT_SYNC_RECEIPTS", 0)
			for _, name := range []string{"skip.txt", "extras", ".hidden", "partial.!QB"} {
				if _, err := os.Lstat(filepath.Join(f.dst, name)); !errors.Is(err, os.ErrNotExist) {
					t.Fatal(name, err)
				}
			}
			outside := filepath.Join(filepath.Dir(f.src), "outside")
			if err := f.event(t.Context(), outside); err == nil {
				t.Fatal("accepted outside event")
			}
			if _, err := f.db.Exec("UPDATE CONFIG_SYNC_PATHS SET ENABLED=0"); err != nil {
				t.Fatal(err)
			}
			newPath := f.put(t, "disabled.txt")
			if err := f.event(t.Context(), newPath); err == nil {
				t.Fatal("accepted disabled watcher event")
			}
			if err := f.run(t.Context(), []string{"1"}); err != nil {
				t.Fatal(err)
			}
			f.count(t, "SELECT COUNT(*) FROM SYNC_HISTORY", 2)
		})
	}
}

func TestClassicDirectSyncRecoversMoveAfterHistoryFailure(t *testing.T) {
	f := newDirectFixture(t, "move")
	src := f.put(t, "film.mkv")
	if _, err := f.db.Exec("CREATE TRIGGER reject_history BEFORE INSERT ON SYNC_HISTORY BEGIN SELECT RAISE(ABORT, 'fixture failure'); END"); err != nil {
		t.Fatal(err)
	}
	if err := f.event(t.Context(), src); err == nil {
		t.Fatal("reported success")
	}
	if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	target := filepath.Join(f.dst, "film.mkv")
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	f.count(t, "SELECT COUNT(*) FROM GO_DIRECT_SYNC_RECEIPTS WHERE STATE='published'", 1)
	if _, err := f.db.Exec("DROP TRIGGER reject_history"); err != nil {
		t.Fatal(err)
	}
	if err := f.run(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	f.count(t, "SELECT COUNT(*) FROM SYNC_HISTORY", 1)
	f.count(t, "SELECT COUNT(*) FROM GO_DIRECT_SYNC_RECEIPTS", 0)
	found, err := transfercache.SyncContains(t.Context(), f.db, src, f.dst)
	current, statErr := os.Stat(target)
	if err != nil || !found || statErr != nil || !os.SameFile(info, current) {
		t.Fatal(found, err, statErr)
	}
}

func TestClassicDirectSyncConcurrentAndUncertainRemote(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses local executable fixture")
	}
	f := newDirectFixture(t, "miniocopy")
	src := f.put(t, "movie.mkv")
	root := filepath.Dir(f.src)
	logpath := filepath.Join(root, "calls")
	t.Setenv("CALL_LOG", logpath)
	t.Setenv("EXIT_CODE", "0")
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(root, "mc"), []byte("#!/bin/sh\nprintf '%s\\n' \"$5\" >> \"$CALL_LOG\"\nsleep 0.2\nexit \"$EXIT_CODE\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	result := make(chan error, 2)
	go func() { result <- f.run(ctx, nil) }()
	go func() { result <- f.event(ctx, src) }()
	for range 2 {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	count := func(want int) {
		t.Helper()
		b, err := os.ReadFile(logpath)
		if err != nil || strings.Count(string(b), "\n") != want {
			t.Fatal(string(b), err)
		}
	}
	count(1)
	f.count(t, "SELECT COUNT(*) FROM SYNC_HISTORY", 1)
	another := f.put(t, "other.mkv")
	t.Setenv("EXIT_CODE", "7")
	if err := f.event(ctx, another); err == nil {
		t.Fatal("lost remote error")
	}
	if err := f.event(ctx, another); err == nil {
		t.Fatal("replayed uncertain operation")
	}
	count(2)
	f.count(t, "SELECT COUNT(*) FROM SYNC_HISTORY", 1)
	if err := os.Remove(another); err != nil {
		t.Fatal(err)
	}
	if err := f.run(ctx, nil); err == nil {
		t.Fatal("lost unresolved receipt after source disappeared")
	}
	f.put(t, "other.mkv")
	raw, _ := json.Marshal(map[string]string{"path": another})
	if err := transfercache.Command(ctx, f.config, "remove", bytes.NewReader(raw), io.Discard); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXIT_CODE", "0")
	if err := f.event(ctx, another); err != nil {
		t.Fatal(err)
	}
	count(3)
	f.count(t, "SELECT COUNT(*) FROM SYNC_HISTORY", 2)
}
