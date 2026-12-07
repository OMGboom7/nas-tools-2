package main

import (
	"os"
	"os/exec"
)

func restartProcess(path string) error {
	child := exec.Command(path, os.Args[1:]...)
	// Explorer-launched GUI applications may have no standard handles. Let
	// os/exec supply NUL for those streams and retain real redirected handles.
	if os.Stdin != nil && os.Stdin.Fd() != ^uintptr(0) && os.Stdin.Fd() != 0 {
		child.Stdin = os.Stdin
	}
	if os.Stdout != nil && os.Stdout.Fd() != ^uintptr(0) && os.Stdout.Fd() != 0 {
		child.Stdout = os.Stdout
	}
	if os.Stderr != nil && os.Stderr.Fd() != ^uintptr(0) && os.Stderr.Fd() != 0 {
		child.Stderr = os.Stderr
	}
	if err := child.Start(); err != nil {
		return err
	}
	return child.Process.Release()
}
