package hardlinks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel    = windows.NewLazySystemDLL("kernel32.dll")
	firstName = kernel.NewProc("FindFirstFileNameW")
	nextName  = kernel.NewProc("FindNextFileNameW")
)

func defaultSearch(ctx context.Context, targets []target) ([][]Link, error) {
	out := make([][]Link, len(targets))
	for i, t := range targets {
		names, err := namesOnVolume(ctx, t)
		if err != nil {
			return nil, err
		}
		out[i] = names
	}
	return out, nil
}
func namesOnVolume(ctx context.Context, t target) ([]Link, error) {
	name, err := windows.UTF16PtrFromString(t.path)
	if err != nil {
		return nil, err
	}
	// Windows extended paths have a maximum length of 32767 UTF-16 code units.
	volume := make([]uint16, 32768)
	if err = windows.GetVolumePathName(name, &volume[0], uint32(len(volume))); err != nil {
		return nil, err
	}
	base := windows.UTF16ToString(volume)
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	h, _, err := firstName.Call(uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&buf[0])))
	if windows.Handle(h) == windows.InvalidHandle {
		return nil, err
	}
	defer windows.FindClose(windows.Handle(h))
	result := []Link{}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		path := filepath.Join(base, strings.TrimLeft(windows.UTF16ToString(buf), `\/`))
		if !samePath(t.path, path) && !strings.Contains(strings.ToUpper(path), `\$RECYCLE.BIN\`) {
			info, e := os.Lstat(path)
			if e == nil && info.Mode().IsRegular() && os.SameFile(info, t.info) {
				result = append(result, link(path))
			}
		}
		n = uint32(len(buf))
		ok, _, e := nextName.Call(h, uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&buf[0])))
		if ok == 0 {
			if errors.Is(e, windows.ERROR_HANDLE_EOF) || errors.Is(e, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return nil, e
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].File < result[j].File })
	return result, nil
}
