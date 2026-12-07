//go:build !windows || !portable

package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/0xforee/nas-tools/backend/internal/runlog"
)

func startServiceLog(_ string, logs *runlog.Buffer) (func(), error) {
	previous := slog.Default()
	slog.SetDefault(slog.New(logs.Capture(slog.NewTextHandler(os.Stderr, nil))))
	return func() { slog.SetDefault(previous) }, nil
}

func startDesktop(string, string, bool, context.CancelFunc) func() { return func() {} }
