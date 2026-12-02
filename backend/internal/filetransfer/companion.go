package filetransfer

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
)

// CompanionSize looks in the same namespace as Transfer. Never interpret a
// missing local mount or a remote authentication error as an absent object.
func CompanionSize(ctx context.Context, mode, target string) (int64, bool, error) {
	if mode == "rclone" || mode == "rclonecopy" || mode == "minio" || mode == "miniocopy" {
		size, exists, directory, err := RemoteStat(ctx, mode, target)
		if directory {
			return 0, false, errors.New("remote target is a directory")
		}
		return size, exists, err
	}
	info, err := os.Stat(target)
	if errors.Is(err, os.ErrNotExist) {
		if _, err = os.Lstat(target); errors.Is(err, os.ErrNotExist) {
			return 0, false, nil
		}
		return 0, false, errors.New("unavailable companion target")
	}
	if err != nil {
		return 0, false, err
	}
	if !info.Mode().IsRegular() {
		return 0, false, errors.New("companion target is not a regular file")
	}
	return info.Size(), true, nil
}

// RemoteStat addresses the configured storage alias even when it is not mounted.
func RemoteStat(ctx context.Context, mode, target string) (int64, bool, bool, error) {
	switch mode {
	case "rclone", "rclonecopy":
		data, err := remoteCommand(ctx, "rclone", "lsjson", "--stat", "--no-mimetype", "NASTOOL:"+strings.ReplaceAll(target, `\`, "/")).Output()
		if err != nil {
			var exited *exec.ExitError
			if errors.As(err, &exited) && (exited.ExitCode() == 3 || exited.ExitCode() == 4) {
				return 0, false, false, nil
			}
			return 0, false, false, err
		}
		var entry struct {
			Size  *int64
			IsDir bool
		}
		if json.Unmarshal(data, &entry) != nil || entry.Size == nil || (!entry.IsDir && *entry.Size < 0) {
			return 0, false, false, errors.New("invalid remote companion file")
		}
		return *entry.Size, true, entry.IsDir, nil
	case "minio", "miniocopy":
		key := strings.TrimPrefix(strings.ReplaceAll(target, `\`, "/"), "/")
		data, err := remoteCommand(ctx, "mc", "--json", "stat", "NASTOOL/"+key).CombinedOutput()
		var result struct {
			Status, Type string
			Size         *int64
			Error        struct {
				Cause struct {
					Message string
					Error   struct{ Code string }
				}
			}
		}
		decodeErr := json.Unmarshal(data, &result)
		if err != nil {
			if decodeErr == nil && result.Status == "error" && (result.Error.Cause.Message == "Object does not exist" || result.Error.Cause.Error.Code == "NoSuchKey" || result.Error.Cause.Error.Code == "NoSuchObject") {
				return 0, false, false, nil
			}
			return 0, false, false, err
		}
		if decodeErr != nil || result.Status != "success" || (result.Type != "file" && result.Type != "folder") || result.Size == nil || *result.Size < 0 {
			return 0, false, false, errors.New("invalid remote companion file")
		}
		return *result.Size, true, result.Type == "folder", nil
	default:
		return 0, false, false, errors.New("invalid remote transfer mode")
	}
}

// Replace links via a sibling temporary entry so failure leaves the original
// audio track in place. Remote modes always address the configured remote.
func TransferCompanion(ctx context.Context, mode, src, dst string, replace bool) error {
	if replace && (mode == "link" || mode == "softlink") {
		return stage(dst, func(tmp string) error { return Transfer(ctx, mode, src, tmp) })
	}
	return Transfer(ctx, mode, src, dst)
}
