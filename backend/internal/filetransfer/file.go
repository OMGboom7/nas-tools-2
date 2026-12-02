// Package filetransfer executes the literal file operations used by classic
// organization, subtitle and scraper callers. Scheduling and history belong to
// their respective callers.
package filetransfer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

type cancellableFile struct {
	ctx context.Context
	f   *os.File
}

func (r cancellableFile) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.f.Read(b)
}

type request struct {
	Mode   string `json:"mode"`
	Source string `json:"source"`
	Target string `json:"target"`
}

func Command(ctx context.Context, in io.Reader, out io.Writer) error {
	var q request
	r := &io.LimitedReader{R: in, N: 1 << 20}
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || r.N == 0 {
		return errors.New("invalid file transfer request")
	}
	return WriteResult(out, Transfer(ctx, q.Mode, q.Source, q.Target))
}

// WriteResult preserves the external transfer client exit code for classic callers.
func WriteResult(out io.Writer, err error) error {
	code, message := 0, ""
	if err != nil {
		code, message = -1, err.Error()
		var exited *exec.ExitError
		if errors.As(err, &exited) {
			code = exited.ExitCode()
		}
	}
	return json.NewEncoder(out).Encode(struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}{code, message})
}

// Transfer executes one operation selected by the caller. Remote modes use the
// existing NASTOOL alias configured for the client on this host.
func Transfer(ctx context.Context, mode, source, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if source == "" || target == "" {
		return errors.New("source and destination are required")
	}
	src, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	switch mode {
	case "rclone", "rclonecopy":
		op := "copyto"
		if mode == "rclone" {
			op = "moveto"
		}
		return remoteCommand(ctx, "rclone", op, src, "NASTOOL:"+strings.ReplaceAll(target, `\`, "/")).Run()
	case "minio", "miniocopy":
		op := "cp"
		if mode == "minio" {
			op = "mv"
		}
		key := strings.TrimPrefix(strings.ReplaceAll(target, `\`, "/"), "/")
		info, err := os.Stat(src)
		if err != nil {
			return err
		}
		args := []string{op}
		if info.IsDir() {
			args = append(args, "--recursive")
		}
		args = append(args, src, "NASTOOL/"+key)
		return remoteCommand(ctx, "mc", args...).Run()
	}
	dst, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	switch mode {
	case "link":
		return hardlink(src, dst)
	case "softlink":
		return os.Symlink(src, dst)
	case "copy", "move":
	default:
		return fmt.Errorf("unknown transfer mode %q", mode)
	}
	if info, err := os.Stat(dst); err == nil && info.IsDir() {
		dst = filepath.Join(dst, filepath.Base(src))
		if mode == "move" {
			if _, err := os.Lstat(dst); err == nil {
				return os.ErrExist
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	if mode == "copy" {
		return copyFile(ctx, src, dst)
	}
	before, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if err = os.Rename(src, dst); err == nil || !crossDevice(err) {
		return err
	}
	if before.IsDir() {
		// Preserve recursive moves used for movie collections, including
		// metadata, sparse files and links across filesystem boundaries.
		return exec.CommandContext(ctx, "mv", src, dst).Run()
	}
	// A cross-device move publishes a complete copy before unlinking the source.
	if before.Mode()&os.ModeSymlink != 0 {
		link, err := os.Readlink(src)
		if err != nil {
			return err
		}
		if err = stage(dst, func(path string) error { return os.Symlink(link, path) }); err != nil {
			return err
		}
	} else if err = copyFile(ctx, src, dst); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := unchanged(src, before, false); err != nil {
		return err
	}
	return os.Remove(src)
}

func unchanged(path string, before os.FileInfo, follow bool) error {
	stat := os.Lstat
	if follow {
		stat = os.Stat
	}
	now, err := stat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(before, now) || now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()) {
		return errors.New("source changed during transfer")
	}
	return nil
}

// Keep the temporary object on the destination filesystem. Only successful
// copies replace an existing directory entry, including an existing hardlink.
func stage(dst string, write func(string) error) error {
	dir, err := os.MkdirTemp(filepath.Dir(dst), ".nastool-transfer-")
	if err != nil {
		return err
	}
	defer os.Remove(dir)
	tmp := filepath.Join(dir, "payload")
	defer os.Remove(tmp)
	if err := write(tmp); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func copyFile(ctx context.Context, src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("source must be a regular file")
	}
	if target, err := os.Stat(dst); err == nil && os.SameFile(info, target) {
		return errors.New("source and destination are the same file")
	}
	return stage(dst, func(path string) error {
		if err := copyWithMetadata(ctx, src, path, info); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return unchanged(src, info, true)
	})
}

func crossDevice(err error) bool {
	return errors.Is(err, syscall.EXDEV) || isWindowsCrossDevice(err)
}
