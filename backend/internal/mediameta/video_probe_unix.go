//go:build unix

package mediameta

import (
	"golang.org/x/sys/unix"
	"os"
)

// A file replaced by a FIFO between inspection and open must not block recognition.
const ProbeReadFlags = os.O_RDONLY | unix.O_NONBLOCK
