package filetransfer

import (
	"context"
	"os"
	"os/exec"
)

func copyWithMetadata(ctx context.Context, src, dst string, _ os.FileInfo) error {
	return exec.CommandContext(ctx, "/bin/cp", "-p", src, dst).Run()
}

func hardlink(src, dst string) error { return os.Link(src, dst) }
