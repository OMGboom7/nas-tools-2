//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package hardlinks

import (
	"os"
	"syscall"
)

func identity(info os.FileInfo) [2]uint64 {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return [2]uint64{uint64(stat.Dev), uint64(stat.Ino)}
	}
	return [2]uint64{}
}
