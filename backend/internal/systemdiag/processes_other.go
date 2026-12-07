//go:build !darwin

package systemdiag

import (
	"context"
	"runtime"
	"slices"
	"time"

	"github.com/shirou/gopsutil/v4/process"
)

func Processes(ctx context.Context) ([]Process, error) {
	pids, err := process.PidsWithContext(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]Process, 0, len(pids))
	now := time.Now()
	for _, pid := range pids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p := process.Process{Pid: pid}
		// Windows removes exited processes from this list and has no zombie state.
		if runtime.GOOS != "windows" {
			status, err := p.StatusWithContext(ctx)
			if err != nil || slices.Contains(status, process.Zombie) {
				continue
			}
		}
		name, err := p.NameWithContext(ctx)
		if err != nil || name == "" {
			continue
		}
		start, err := p.CreateTimeWithContext(ctx)
		if err != nil || start <= 0 {
			continue
		}
		memory, err := p.MemoryInfoWithContext(ctx)
		if err != nil || memory == nil {
			continue
		}
		rows = append(rows, processRow(pid, name, time.UnixMilli(start), now, memory.RSS))
	}
	return rows, nil
}
