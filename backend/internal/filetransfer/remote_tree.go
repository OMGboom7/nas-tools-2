package filetransfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// CopyRemoteTreeFile leaves the source in place so the caller can commit its
// marker or finish the disc before releasing move sources. A pre-existing disc
// member or an unacknowledged upload must match byte-for-byte.
func CopyRemoteTreeFile(ctx context.Context, mode, src, target string) (bool, error) {
	written, _, err := copyRemoteTreeFile(ctx, mode, src, target)
	return written, err
}

func copyRemoteTreeFile(ctx context.Context, mode, src, target string) (bool, string, error) {
	size, exists, err := CompanionSize(ctx, mode, target)
	if err != nil {
		return false, "", err
	}
	f, err := os.Open(src)
	if err != nil {
		return false, "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false, "", err
	}
	if !info.Mode().IsRegular() || exists && size != info.Size() {
		return false, "", errors.New("远端文件与源文件不一致")
	}
	src, err = filepath.Abs(src)
	if err != nil {
		return false, "", err
	}
	client, address, err := remoteAddress(mode, target)
	if err != nil {
		return false, "", err
	}
	if !exists {
		args := []string{"copyto", "--immutable", src, address}
		if client == "mc" {
			args = []string{"cp", src, address}
		}
		if err := remoteCommand(ctx, client, args...).Run(); err != nil {
			return false, "", err
		}
	}
	local, remote := sha256.New(), sha256.New()
	if _, err := io.Copy(local, &cancellableFile{ctx: ctx, f: f}); err != nil {
		return false, "", err
	}
	read := remoteCommand(ctx, client, "cat", address)
	read.Stdout = remote
	if err := read.Run(); err != nil {
		return false, "", err
	}
	if !bytes.Equal(local.Sum(nil), remote.Sum(nil)) {
		return false, "", errors.New("远端文件内容核对失败")
	}
	return !exists, hex.EncodeToString(local.Sum(nil)), nil
}
