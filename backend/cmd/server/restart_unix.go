//go:build !windows

package main

import (
	"os"
	"syscall"
)

func restartProcess(path string) error { return syscall.Exec(path, os.Args, os.Environ()) }
