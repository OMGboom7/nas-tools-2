package filetransfer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestFileModesAndPublication(t *testing.T) {
	root := t.TempDir()
	put := func(name, data string) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(data), 0640); err != nil {
			t.Fatal(err)
		}
		return path
	}
	read := func(path, want string) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil || string(b) != want {
			t.Fatalf("%s: %q %v", path, b, err)
		}
	}
	run := func(mode, src, dst string) {
		t.Helper()
		if err := Transfer(t.Context(), mode, src, dst); err != nil {
			t.Fatal(err)
		}
	}
	src := put("media [1] ; $.mkv", "fixture")
	mtime := time.Unix(1610000000, 0)
	if err := os.Chtimes(src, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	targetDir := filepath.Join(root, "library")
	if err := os.Mkdir(targetDir, 0755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(targetDir, filepath.Base(src))
	run("copy", src, targetDir)
	read(dst, "fixture")
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.Stat(src)
	if err != nil || info.ModTime() != original.ModTime() || info.Mode().Perm() != original.Mode().Perm() || os.SameFile(info, original) {
		t.Fatalf("copied metadata %v %v", info, original)
	}
	hard := filepath.Join(root, "hard")
	run("link", dst, hard)
	linked, err := os.Stat(hard)
	if err != nil || !os.SameFile(info, linked) {
		t.Fatal(err)
	}
	run("copy", put("new", "replacement"), dst)
	read(hard, "fixture")
	read(dst, "replacement")
	for _, mode := range []string{"link", "softlink"} {
		if mode == "softlink" && runtime.GOOS == "windows" {
			continue // creating symlinks can require elevated privileges
		}
		if err := Transfer(t.Context(), mode, src, dst); !errors.Is(err, os.ErrExist) {
			t.Fatal(mode, err)
		}
	}
	if runtime.GOOS != "windows" {
		sym := filepath.Join(root, "soft")
		run("softlink", src, sym)
		if got, err := os.Readlink(sym); err != nil || got != src {
			t.Fatal(got, err)
		}
	}
	if err := Transfer(t.Context(), "copy", src, src); err == nil {
		t.Fatal("copied a file onto itself")
	}
	run("move", src, dst)
	read(dst, "fixture")
	if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	// A move must not rename through a sibling sharing the target basename.
	sibling := put("protected", "sibling")
	another := put("another", "moving")
	run("move", another, filepath.Join(targetDir, "protected"))
	read(sibling, "sibling")
	run("move", sibling, targetDir+"-file")
	read(targetDir+"-file", "sibling")
	empty := filepath.Join(root, "empty")
	if err := os.Mkdir(empty, 0755); err != nil {
		t.Fatal(err)
	}
	run("move", empty, filepath.Join(targetDir, "collection"))
	if info, err := os.Stat(filepath.Join(targetDir, "collection")); err != nil || !info.IsDir() {
		t.Fatal(err)
	}
}

func TestFailedTransferKeepsExistingFiles(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "target")
	if err := os.WriteFile(dst, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	err := stage(dst, func(path string) error {
		if err := os.WriteFile(path, []byte("partial"), 0600); err != nil {
			return err
		}
		return context.Canceled
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "original" {
		t.Fatal(string(got))
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Transfer(ctx, "move", dst, filepath.Join(dir, "new")); err != context.Canceled {
		t.Fatal(err)
	}
	for _, input := range []string{`{}`, `{"mode":"other","source":"a","target":"b"}`} {
		var result bytes.Buffer
		if err := Command(t.Context(), strings.NewReader(input), &result); err != nil {
			t.Fatal(err)
		}
		var reply struct{ Code int }
		if err := json.Unmarshal(result.Bytes(), &reply); err != nil || reply.Code != -1 {
			t.Fatal(result.String(), err)
		}
	}
	if err := Command(t.Context(), strings.NewReader(`{}{}`), &bytes.Buffer{}); err == nil {
		t.Fatal("trailing payload accepted")
	}
}

func TestRemoteFileArgumentsAndExitCode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses local POSIX fixture executables")
	}
	dir := t.TempDir()
	record := filepath.Join(dir, "arguments")
	t.Setenv("ARG_RECORD", record)
	t.Setenv("PATH", dir)
	t.Setenv("FIXTURE_EXIT", "0")
	for _, name := range []string{"rclone", "mc"} {
		script := "#!/bin/sh\nprintf '%s\\n' \"$0\" \"$@\" > \"$ARG_RECORD\"\nexit \"$FIXTURE_EXIT\"\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.Join(dir, "name; movie.mkv")
	if err := os.WriteFile(src, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ mode, cmd, op, remote string }{
		{"rclonecopy", "rclone", "copyto", "NASTOOL:/bucket/films/a & b"},
		{"rclone", "rclone", "moveto", "NASTOOL:/bucket/films/a & b"},
		{"miniocopy", "mc", "cp", "NASTOOL/bucket/films/a & b"},
		{"minio", "mc", "mv", "NASTOOL/bucket/films/a & b"},
	} {
		q := request{tc.mode, src, `/bucket\films/a & b`}
		if err := Transfer(t.Context(), q.Mode, q.Source, q.Target); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(record)
		want := []string{filepath.Join(dir, tc.cmd), tc.op}
		want = append(want, src, tc.remote, "")
		if err != nil || string(b) != strings.Join(want, "\n") {
			t.Fatal(string(b), err)
		}
	}
	t.Setenv("FIXTURE_EXIT", "17")
	var out bytes.Buffer
	raw, _ := json.Marshal(request{Mode: "minio", Source: src, Target: "to"})
	if err := Command(t.Context(), bytes.NewReader(raw), &out); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Code    int
		Message string
	}
	if err := json.Unmarshal(out.Bytes(), &reply); err != nil || reply.Code != 17 || reply.Message == "" {
		t.Fatal(out.String(), err)
	}
}
