package filetransfer

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestCopyLinuxUserAttributes(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
	if err := os.WriteFile(src, []byte("data"), 0640); err != nil {
		t.Fatal(err)
	}
	if err := unix.Setxattr(src, "user.nastool", []byte("tag"), 0); err != nil {
		if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EPERM) {
			t.Skip("fixture filesystem has no writable user attributes")
		}
		t.Fatal(err)
	}
	if err := Transfer(t.Context(), "copy", src, dst); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 3)
	n, err := unix.Getxattr(dst, "user.nastool", data)
	if err != nil || n != len(data) || string(data) != "tag" {
		t.Fatalf("attribute: %q %v", data, err)
	}
}
