package maintenance

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/organization"
)

func TestSystemUpdatePackageAndRunningProcess(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("POSIX package fixture")
	}
	root := t.TempDir()
	cfg := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(cfg, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	proc := filepath.Join(root, "proc")
	pid := filepath.Join(proc, "18")
	if err := os.MkdirAll(pid, 0700); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(root, "nastool")
	log := filepath.Join(root, "calls")
	t.Setenv("NASTOOL_FIXTURE_RUNS", log)
	if err := os.WriteFile(program, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$NASTOOL_FIXTURE_RUNS\"\nexit \"${NASTOOL_FIXTURE_CODE:-0}\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	run := func(want bool, fail bool) {
		t.Helper()
		restart, err := updatePackage(t.Context(), cfg, program, proc)
		if restart != want || (err != nil) != fail {
			t.Fatal(restart, err)
		}
	}
	cmdline := filepath.Join(pid, "cmdline")
	for _, cmd := range []string{"/bin/sh\x00/fixture/nastool\x00update\x00", "/fixture/nastool\x00update\x00"} {
		if err := os.WriteFile(cmdline, []byte(cmd), 0600); err != nil {
			t.Fatal(err)
		}
		run(false, false)
	}
	if err := os.WriteFile(cmdline, []byte("viewer\x00notes about nastool update\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	locks, err := organization.OpenJobLocks(cfg)
	if err != nil {
		t.Fatal(err)
	}
	g, err := locks.AcquireJob(t.Context(), "synology-package-update")
	if err != nil {
		t.Fatal(err)
	}
	run(false, false)
	g.Close()
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	t.Setenv("NASTOOL_FIXTURE_CODE", "1")
	run(false, true)
	t.Setenv("NASTOOL_FIXTURE_CODE", "0")
	run(true, false)
	data, err := os.ReadFile(log)
	if err != nil || string(data) != "update\nupdate\n" {
		t.Fatal(string(data), err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if restart, err := updatePackage(ctx, cfg, program, proc); restart || !errors.Is(err, context.Canceled) {
		t.Fatal(restart, err)
	}
}

func TestPackageOwnershipThroughInstallationSymlink(t *testing.T) {
	parent := t.TempDir()
	installed := filepath.Join(parent, "package")
	unrelated := installed + "-source"
	for _, dir := range []string{installed, unrelated} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "server"), nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	entry := filepath.Join(parent, "current")
	if err := os.Symlink(installed, entry); err != nil {
		t.Skip(err)
	}
	root, err := filepath.EvalSymlinks(entry)
	if err != nil {
		t.Fatal(err)
	}
	if !packageOwnsExecutable(root, filepath.Join(entry, "server")) || packageOwnsExecutable(root, filepath.Join(unrelated, "server")) || packageOwnsExecutable(root, "") {
		t.Fatal("wrong installation selected")
	}
}
