package filetransfer

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var copyFileW = windows.NewLazySystemDLL("kernel32.dll").NewProc("CopyFileW")

func copyWithMetadata(ctx context.Context, src, dst string, _ os.FileInfo) error {
	from, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	ok, _, callErr := copyFileW.Call(uintptr(unsafe.Pointer(from)), uintptr(unsafe.Pointer(to)), 1)
	if ok == 0 {
		return callErr
	}
	return ctx.Err()
}
func hardlink(src, dst string) error      { return os.Link(src, dst) }
func isWindowsCrossDevice(err error) bool { return errors.Is(err, windows.ERROR_NOT_SAME_DEVICE) }

func remoteCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}
