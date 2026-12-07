//go:build portable && windows

package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/runlog"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

const (
	trayEvent = win.WM_APP + 1
	openHome  = 1
	openLogs  = 2
	closeApp  = 3
)

func startServiceLog(path string, logs *runlog.Buffer) (func(), error) {
	dir := filepath.Join(filepath.Dir(path), "logs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "nas-tools.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	previous := slog.Default()
	slog.SetDefault(slog.New(logs.Capture(slog.NewTextHandler(f, nil))))
	return func() { slog.SetDefault(previous); f.Close() }, nil
}

func desktopHomepage(path, address string, tls bool) string {
	if cfg, err := config.NewStore(path).Snapshot(); err == nil {
		app, _ := cfg["app"].(map[string]any)
		domain, _ := app["domain"].(string)
		u, err := url.Parse(domain)
		if err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" {
			return u.String()
		}
	}
	host, port, _ := net.SplitHostPort(address)
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "localhost"
	}
	u := url.URL{Scheme: "http", Host: net.JoinHostPort(host, port)}
	if tls {
		u.Scheme = "https"
	}
	return u.String()
}

func openDesktopTarget(target string) {
	p, err := windows.UTF16PtrFromString(target)
	if err != nil || windows.ShellExecute(0, nil, p, nil, nil, win.SW_SHOWNORMAL) != nil {
		slog.Warn("Windows could not open the requested browser or log directory")
	}
}

func startDesktop(path, address string, tls bool, cancel context.CancelFunc) func() {
	home := desktopHomepage(path, address, tls)
	dir, err := filepath.Abs(filepath.Join(filepath.Dir(path), "logs"))
	if err != nil {
		slog.Error("cannot resolve log directory", "error", err)
		return func() {}
	}
	return runDesktopTray(func() { openDesktopTarget(home) }, func() { openDesktopTarget(dir) }, cancel)
}

// A hidden top-level window receives shell notifications, including TaskbarCreated
// when Explorer restarts. All window and menu calls use the owning OS thread.
func runDesktopTray(home, logs, quit func()) func() {
	ready := make(chan win.HWND, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := desktopMessageLoop(ready, home, logs, quit); err != nil {
			slog.Warn("Windows notification area unavailable", "error", err)
		}
		close(ready)
	}()
	hwnd := <-ready
	return func() {
		select {
		case <-done:
			return
		default:
			if hwnd != 0 {
				win.PostMessage(hwnd, win.WM_CLOSE, 0, 0)
			}
			<-done
		}
	}
}

func desktopMessageLoop(ready chan<- win.HWND, home, logs, quit func()) error {
	class := windows.StringToUTF16Ptr("NASToolsDesktopWindow")
	instance := win.GetModuleHandle(nil)
	menu := win.CreatePopupMenu()
	if menu == 0 {
		return fmt.Errorf("create tray menu")
	}
	defer win.DestroyMenu(menu)
	for i, name := range []string{"打开主页", "查看日志", "退出"} {
		item := win.MENUITEMINFO{FMask: win.MIIM_STRING | win.MIIM_ID, WID: uint32(i + 1), DwTypeData: windows.StringToUTF16Ptr(name)}
		item.CbSize = uint32(unsafe.Sizeof(item))
		if !win.InsertMenuItem(menu, uint32(i), true, &item) {
			return fmt.Errorf("add tray menu item %d", i)
		}
	}
	icon := win.NOTIFYICONDATA{UID: 1, UFlags: win.NIF_ICON | win.NIF_MESSAGE | win.NIF_TIP, UCallbackMessage: trayEvent}
	icon.CbSize = uint32(unsafe.Sizeof(icon))
	icon.HIcon = win.LoadIcon(instance, win.MAKEINTRESOURCE(1))
	copy(icon.SzTip[:], windows.StringToUTF16("NAS Tools"))
	taskbar := win.RegisterWindowMessage(windows.StringToUTF16Ptr("TaskbarCreated"))
	choose := func(id uintptr, hwnd win.HWND) {
		switch id {
		case openHome:
			home()
		case openLogs:
			logs()
		case closeApp:
			win.PostMessage(hwnd, win.WM_CLOSE, 0, 0)
		}
	}
	wndProc := syscall.NewCallback(func(hwnd win.HWND, msg uint32, w, l uintptr) uintptr {
		switch msg {
		case trayEvent:
			switch l {
			case win.WM_LBUTTONDBLCLK:
				home()
			case win.WM_RBUTTONUP:
				var point win.POINT
				if win.GetCursorPos(&point) {
					win.SetForegroundWindow(hwnd)
					id := win.TrackPopupMenu(menu, win.TPM_RETURNCMD|win.TPM_RIGHTBUTTON, point.X, point.Y, 0, hwnd, nil)
					choose(uintptr(id), hwnd)
					win.PostMessage(hwnd, win.WM_NULL, 0, 0)
				}
			}
		case win.WM_COMMAND:
			choose(w&0xffff, hwnd)
		case win.WM_CLOSE:
			quit()
			win.PostQuitMessage(0)
		case taskbar:
			if taskbar != 0 && icon.HWnd != 0 {
				win.Shell_NotifyIcon(win.NIM_ADD, &icon)
			}
		default:
			return win.DefWindowProc(hwnd, msg, w, l)
		}
		return 0
	})
	wc := win.WNDCLASSEX{LpfnWndProc: wndProc, HInstance: instance, LpszClassName: class}
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	if win.RegisterClassEx(&wc) == 0 {
		return fmt.Errorf("register tray window")
	}
	defer windows.NewLazySystemDLL("user32.dll").NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(class)), uintptr(instance))
	hwnd := win.CreateWindowEx(0, class, class, 0, 0, 0, 0, 0, 0, 0, instance, nil)
	if hwnd == 0 {
		return fmt.Errorf("create tray window")
	}
	defer win.DestroyWindow(hwnd)
	icon.HWnd = hwnd
	ready <- hwnd
	defer win.Shell_NotifyIcon(win.NIM_DELETE, &icon)
	if win.Shell_NotifyIcon(win.NIM_ADD, &icon) {
		home()
	}
	var msg win.MSG
	for {
		switch win.GetMessage(&msg, 0, 0, 0) {
		case -1:
			return fmt.Errorf("read tray message")
		case 0:
			return nil
		}
		win.TranslateMessage(&msg)
		win.DispatchMessage(&msg)
	}
}
