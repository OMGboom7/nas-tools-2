//go:build !linux && !darwin && !windows

package filetransfer

import (
	"context"
	"os"
	"os/exec"
)

func copyWithMetadata(ctx context.Context, src, dst string, _ os.FileInfo) error {
	return exec.CommandContext(ctx, "cp", "-p", src, dst).Run()
}
func hardlink(src, dst string) error  { return os.Link(src, dst) }
func isWindowsCrossDevice(error) bool { return false }

func remoteCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}
