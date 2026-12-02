package filetransfer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// A remote key may also be visible via a local mount. A move must not retire
// the installed file via another spelling or hard link to its local source.
func SameMountedFile(source, target string) bool {
	if target == "" {
		return false
	}
	if filepath.Clean(source) == filepath.Clean(target) {
		return true
	}
	a, err := os.Stat(source)
	if err != nil {
		return false
	}
	b, err := os.Stat(target)
	return err == nil && os.SameFile(a, b)
}

func remoteAddress(mode, target string) (client, address string, err error) {
	key := strings.ReplaceAll(target, `\`, "/")
	switch mode {
	case "rclone", "rclonecopy":
		return "rclone", "NASTOOL:" + key, nil
	case "minio", "miniocopy":
		return "mc", "NASTOOL/" + strings.TrimPrefix(key, "/"), nil
	}
	return "", "", errors.New("invalid remote transfer mode")
}

// RemoteFileDigest hashes the provider's actual object, including for storage
// with no local mount. A truncated but successful response cannot authorize a change.
func RemoteFileDigest(ctx context.Context, mode, target string, size int64) (string, error) {
	client, key, err := remoteAddress(mode, target)
	if err != nil {
		return "", err
	}
	cmd := remoteCommand(ctx, client, "cat", key)
	r, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err = cmd.Start(); err != nil {
		return "", err
	}
	hash := sha256.New()
	n, readErr := io.Copy(hash, r)
	err = cmd.Wait()
	if readErr != nil {
		return "", readErr
	}
	if err != nil {
		return "", err
	}
	if n != size {
		return "", errors.New("远端文件长度已变化")
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func verifyRemoteVersion(ctx context.Context, mode, target, version string) error {
	size, exists, err := CompanionSize(ctx, mode, target)
	if err != nil {
		return err
	}
	if !exists {
		return os.ErrNotExist
	}
	got, err := RemoteFileDigest(ctx, mode, target, size)
	if err != nil {
		return err
	}
	if got != version {
		return errors.New("远端文件内容已变化")
	}
	return nil
}

func RemoveRemoteVersion(ctx context.Context, mode, target, version string) error {
	if err := verifyRemoteVersion(ctx, mode, target, version); err != nil {
		return err
	}
	client, key, err := remoteAddress(mode, target)
	if err != nil {
		return err
	}
	verb := "deletefile"
	if client == "mc" {
		verb = "rm"
	}
	return remoteCommand(ctx, client, verb, key).Run()
}

func copyRemoteVersion(ctx context.Context, mode, from, to string, replace bool) error {
	client, src, err := remoteAddress(mode, from)
	if err != nil {
		return err
	}
	_, dst, _ := remoteAddress(mode, to)
	if client == "mc" {
		return remoteCommand(ctx, client, "cp", src, dst).Run()
	}
	flag := "--immutable"
	if replace {
		flag = "--ignore-times"
	}
	return remoteCommand(ctx, client, "copyto", flag, src, dst).Run()
}

// PublishRemoteFile keeps the local source until the whole release is
// acknowledged. On a same-key replacement retain the old bytes and the
// staged incoming bytes if the final provider write or readback fails.
func PublishRemoteFile(ctx context.Context, mode, source, target, previous string) error {
	if SameMountedFile(source, target) {
		return errors.New("源文件和远端挂载文件相同")
	}
	if previous == "" {
		written, err := CopyRemoteTreeFile(ctx, mode, source, target)
		if err == nil && !written {
			return os.ErrExist
		}
		return err
	}
	if err := verifyRemoteVersion(ctx, mode, target, previous); err != nil {
		return err
	}
	stage := filepath.Join(filepath.Dir(target), ".nastool-upload-"+rand.Text())
	old := stage + ".previous"
	written, incoming, err := copyRemoteTreeFile(ctx, mode, source, stage)
	if err != nil {
		return err
	}
	if !written {
		return os.ErrExist
	}
	if err = copyRemoteVersion(ctx, mode, target, old, false); err != nil {
		return err
	}
	if err = verifyRemoteVersion(ctx, mode, old, previous); err != nil {
		return err
	}
	if err = verifyRemoteVersion(ctx, mode, target, previous); err != nil {
		return err
	}
	if err = copyRemoteVersion(ctx, mode, stage, target, true); err == nil {
		err = verifyRemoteVersion(ctx, mode, target, incoming)
	}
	if err != nil {
		return fmt.Errorf("远端覆盖未确认，原版本保存在 %s，新版本保存在 %s: %w", old, stage, err)
	}
	if err = RemoveRemoteVersion(ctx, mode, old, previous); err != nil {
		return err
	}
	return RemoveRemoteVersion(ctx, mode, stage, incoming)
}
