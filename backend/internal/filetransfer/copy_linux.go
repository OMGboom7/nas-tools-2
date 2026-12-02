package filetransfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

func copyWithMetadata(ctx context.Context, src, path string, info os.FileInfo) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(in.Fd()), &st); err != nil {
		return err
	}
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, cancellableFile{ctx, in}); err != nil {
		return err
	}
	if err := copyAttributes(int(in.Fd()), int(out.Fd())); err != nil {
		return err
	}
	if err := out.Chmod(info.Mode()); err != nil {
		return err
	}
	if err := os.Chtimes(path, time.Unix(st.Atim.Unix()), info.ModTime()); err != nil {
		return err
	}
	return out.Sync()
}

func optionalAttr(err error) bool {
	return errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.ENODATA) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.EPERM)
}

func copyAttributes(src, dst int) error {
	size, err := unix.Flistxattr(src, nil)
	if optionalAttr(err) {
		return nil
	}
	if err != nil || size == 0 {
		return err
	}
	names := make([]byte, size)
	n, err := unix.Flistxattr(src, names)
	if err != nil {
		return err
	}
	for _, key := range bytes.Split(names[:n], []byte{0}) {
		if len(key) == 0 {
			continue
		}
		name := string(key)
		size, err := unix.Fgetxattr(src, name, nil)
		if optionalAttr(err) {
			continue
		}
		if err != nil {
			return err
		}
		value := make([]byte, size)
		n, err := unix.Fgetxattr(src, name, value)
		if err == nil && n > len(value) {
			return unix.ERANGE
		}
		if err == nil {
			err = unix.Fsetxattr(dst, name, value[:n], 0)
		}
		if err != nil && !optionalAttr(err) {
			return err
		}
	}
	return nil
}

func hardlink(src, dst string) error {
	err := os.Link(src, dst)
	if err == nil || errors.Is(err, os.ErrExist) {
		return err
	}
	release, readErr := os.ReadFile("/proc/sys/kernel/osrelease")
	if readErr != nil || !bytes.Contains(release, []byte("-z4-")) {
		return err
	}
	// Some Z4 systems support link creation only in the parent of the
	// destination folder. Use a private name and publish without replacement.
	dir, err := os.MkdirTemp(filepath.Dir(filepath.Dir(dst)), ".nastool-link-")
	if err != nil {
		return err
	}
	defer os.Remove(dir)
	path := filepath.Join(dir, "link")
	if err := os.Link(src, path); err != nil {
		return err
	}
	defer os.Remove(path)
	return unix.Renameat2(unix.AT_FDCWD, path, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE)
}
