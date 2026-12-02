package main

import "os"

func restartProcess(path string) error {
	child, err := os.StartProcess(path, os.Args, &os.ProcAttr{Env: os.Environ(), Files: []*os.File{os.Stdin, os.Stdout, os.Stderr}})
	if err != nil {
		return err
	}
	return child.Release()
}
