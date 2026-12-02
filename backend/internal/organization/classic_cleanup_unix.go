//go:build darwin || linux

package organization

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Move the candidate under its own name into a private sibling directory. A
// replacement captured by the rename can be restored without overwriting a
// new arrival. After a process interruption the original name remains visible
// inside the hold, and subsequent selections leave the hold alone.
func cleanupRemove(dir *os.File, name string, expected cleanupEntry) error {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	holdName := ".nastool-cleanup-" + hex.EncodeToString(nonce[:])
	fd := int(dir.Fd())
	if err := unix.Mkdirat(fd, holdName, 0700); err != nil {
		return err
	}
	hold, err := discDir(dir, holdName)
	if err != nil {
		return err
	}
	defer hold.Close()
	holdFD := int(hold.Fd())
	if err := renameNoReplace(fd, name, holdFD, name); err != nil {
		_ = unix.Unlinkat(fd, holdName, unix.AT_REMOVEDIR)
		return err
	}
	entry, _, err := cleanupIdentify(hold, name)
	if err == nil && entry != expected {
		err = errKeepSource
	}
	if err == nil {
		flags := 0
		if expected.Directory {
			flags = unix.AT_REMOVEDIR
		}
		err = unix.Unlinkat(holdFD, name, flags)
	}
	if err != nil {
		if restore := renameNoReplace(holdFD, name, fd, name); restore != nil {
			return fmt.Errorf("原路径已变化，请核对 %s: %w", filepath.Join(dir.Name(), holdName, name), restore)
		}
		_ = unix.Unlinkat(fd, holdName, unix.AT_REMOVEDIR)
		return err
	}
	return unix.Unlinkat(fd, holdName, unix.AT_REMOVEDIR)
}
