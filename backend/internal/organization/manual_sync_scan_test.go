package organization

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestManualSyncPaths(t *testing.T) {
	root := t.TempDir()
	files := []string{"first.MKV", "note.txt", "Disc/BDMV/index.bdmv", "series/E01.ts", "part.!qB", "temp.!qb/next.mkv",
		".hidden/movie.mkv", "#recycle/old.mkv", "@Recycle/old.mkv", "@eaDir-preview/old.mkv"}
	for _, f := range files {
		path := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("fixture"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	check := func(source string, rename int64, expected ...string) {
		t.Helper()
		got, err := manualSyncPaths(t.Context(), SyncRecord{Source: source, Rename: rename})
		if err != nil {
			t.Fatal(err)
		}
		for i := range expected {
			expected[i] = filepath.Join(root, expected[i])
		}
		slices.Sort(got)
		slices.Sort(expected)
		if !slices.Equal(got, expected) {
			t.Fatalf("paths: %q, want %q", got, expected)
		}
	}
	check(root, 0, "first.MKV", "note.txt", "series/E01.ts", "Disc/BDMV/index.bdmv")
	check(root, 1, "first.MKV", "Disc", "series", "temp.!qb")
	check(filepath.Join(root, "first.MKV"), 1, "first.MKV")
	check(filepath.Join(root, "missing"), 0)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := manualSyncPaths(ctx, SyncRecord{Source: root}); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestManualSyncScanCommand(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(configPath, []byte("app: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE CONFIG_SYNC_PATHS (ID INTEGER PRIMARY KEY, SOURCE, DEST, UNKNOWN, MODE, COMPATIBILITY, RENAME, ENABLED, NOTE, LOCATING)"); err != nil {
		t.Fatal(err)
	}
	source := func(name string) string { return filepath.Join(root, name) }
	for i, name := range []string{"c", "a", "b", "disabled"} {
		path := source(name)
		if err := os.Mkdir(path, 0755); err != nil {
			t.Fatal(err)
		}
		if name != "b" {
			if err := os.WriteFile(filepath.Join(path, "movie.mkv"), []byte(name), 0644); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := db.Exec("INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,DEST,MODE,ENABLED) VALUES(?,?,?,?,?)", i+1, path, source("dest"), "copy", name != "disabled"); err != nil {
			t.Fatal(err)
		}
	}
	input, writer := io.Pipe()
	reader, output := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := ManualSyncScanCommand(t.Context(), configPath, input, output)
		output.CloseWithError(err)
		input.CloseWithError(err)
		done <- err
	}()
	defer writer.Close()
	defer reader.Close()
	if _, err := io.WriteString(writer, "{\"ids\":null}\n"); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(reader)
	for _, want := range []string{"a", "b", "c"} {
		var result struct {
			Source string
			Paths  []string
			Mode   string
		}
		if err := dec.Decode(&result); err != nil {
			t.Fatal(err)
		}
		if result.Source != source(want) || len(result.Paths) != 1 || result.Mode != "copy" {
			t.Fatal(result)
		}
		if want == "a" {
			// Running "a" creates the input to "b".
			if err := os.WriteFile(filepath.Join(source("b"), "movie.mkv"), []byte("new"), 0644); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := io.WriteString(writer, "next\n"); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	req := "{\"ids\":[\"4\",\"9\",\"1\",\"4\"]}\nnext\nnext\n"
	if err := ManualSyncScanCommand(t.Context(), configPath, strings.NewReader(req), &buffer); err != nil {
		t.Fatal(err)
	}
	dec = json.NewDecoder(&buffer)
	for _, name := range []string{"disabled", "c"} {
		var group struct{ Source string }
		if err := dec.Decode(&group); err != nil || group.Source != source(name) {
			t.Fatal(group, err)
		}
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		t.Fatal(err, extra)
	}
	for _, invalid := range []string{"{}", "null", "{\"ids\":[\"0\"]}", "{\"ids\":[\"../a\"]}"} {
		if err := ManualSyncScanCommand(t.Context(), configPath, strings.NewReader(invalid), io.Discard); err == nil {
			t.Fatal(invalid)
		}
	}
	if err := ManualSyncScanCommand(t.Context(), configPath, strings.NewReader("{\"ids\":[\"1\"]}\n"), io.Discard); err == nil {
		t.Fatal("lost consumer acknowledgement")
	}
}
