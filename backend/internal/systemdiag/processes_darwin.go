package systemdiag

import (
	"context"
	"sort"
	"time"

	"github.com/shirou/gopsutil/v4/process"
	"golang.org/x/sys/unix"
)

// Read status and creation time in one kernel snapshot. The library's Darwin
// Status method starts a separate ps process for every PID.
func Processes(ctx context.Context) ([]Process, error) {
	entries, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	const zombie = 5 // SZOMB, sys/proc.h
	rows := make([]Process, 0, len(entries))
	now := time.Now()
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		proc := entry.Proc
		if proc.P_stat == zombie || proc.P_starttime.Sec <= 0 {
			continue
		}
		p := process.Process{Pid: proc.P_pid}
		name, err := p.NameWithContext(ctx)
		if err != nil || name == "" {
			name = unix.ByteSliceToString(proc.P_comm[:])
		}
		memory, err := p.MemoryInfoWithContext(ctx)
		if err != nil || memory == nil || name == "" {
			continue
		}
		start := time.Unix(proc.P_starttime.Sec, int64(proc.P_starttime.Usec)*1000)
		rows = append(rows, processRow(proc.P_pid, name, start, now, memory.RSS))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	return rows, nil
}
