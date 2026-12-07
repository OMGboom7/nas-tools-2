//go:build !windows || !portable

package main

import "context"

func startDesktopLog(string) (func(), error) { return func() {}, nil }

func startDesktop(string, string, bool, context.CancelFunc) func() { return func() {} }
