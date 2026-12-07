//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package config

import (
	"os"
	"syscall"
)

// The lock must survive replacement of config.yaml by a different process.
func lockConfigWrite(path string) (func(), error) {
	file, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return func() { file.Close() }, nil
}
