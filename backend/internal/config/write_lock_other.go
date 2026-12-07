//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly && !windows

package config

import "os"

// Use exclusive creation on platforms without the native advisory lock.
func lockConfigWrite(path string) (func(), error) {
	name := path + ".lock"
	file, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	return func() { file.Close(); os.Remove(name) }, nil
}
