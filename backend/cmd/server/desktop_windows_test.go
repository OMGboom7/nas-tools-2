//go:build windows && portable

package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/lxn/win"
)

func TestDesktopTrayMessages(t *testing.T) {
	ready := make(chan win.HWND, 1)
	done := make(chan error, 1)
	events := make(chan string, 8)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		done <- desktopMessageLoop(ready, func() { events <- "home" }, func() { events <- "logs" }, func() { events <- "quit" })
	}()
	var hwnd win.HWND
	select {
	case hwnd = <-ready:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(10 * time.Second):
		t.Fatal("desktop window did not start")
	}
	win.PostMessage(hwnd, trayEvent, 1, win.WM_LBUTTONDBLCLK)
	win.PostMessage(hwnd, win.WM_COMMAND, openLogs, 0)
	win.PostMessage(hwnd, win.WM_COMMAND, closeApp, 0)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("desktop window did not exit")
	}
	close(events)
	var got []string
	for action := range events {
		got = append(got, action)
	}
	// Explorer may also have opened the homepage when the icon was added.
	if n := len(got); n < 3 || got[n-3] != "home" || got[n-2] != "logs" || got[n-1] != "quit" {
		t.Fatalf("tray actions = %v", got)
	}
}

func TestDesktopHomepage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	for _, tc := range []struct {
		domain, address string
		secure          bool
		want            string
	}{
		{"https://example.invalid/nas", "[::]:4000", true, "https://example.invalid/nas"},
		{"", "[::]:4000", true, "https://localhost:4000"},
		{"file:///unrelated", "127.0.0.1:3200", false, "http://127.0.0.1:3200"},
	} {
		if err := os.WriteFile(path, []byte("app: {domain: '"+tc.domain+"'}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := desktopHomepage(path, tc.address, tc.secure); got != tc.want {
			t.Fatalf("homepage = %q, want %q", got, tc.want)
		}
	}
}
