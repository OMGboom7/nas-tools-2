//go:build linux || darwin

package filetransfer

import (
	"context"
	"os"
	"os/exec"
)

// cp -p on macOS preserves resource forks, file flags and timestamps. Linux
// uses descriptor-based metadata copying and does not depend on a cp variant.
func isWindowsCrossDevice(error) bool { return false }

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

func remoteCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}
