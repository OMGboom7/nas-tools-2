//go:build linux || darwin

package filetransfer

import (
	"context"
	"os/exec"
)

// cp -p on macOS preserves resource forks, file flags and timestamps. Linux
// uses descriptor-based metadata copying and does not depend on a cp variant.
func isWindowsCrossDevice(error) bool { return false }

func remoteCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}
