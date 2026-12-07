package systemdiag

import (
	"fmt"
	"math"
	"time"
)

type Process struct {
	ID     int32   `json:"id"`
	Name   string  `json:"name"`
	Time   string  `json:"time"`
	Memory float64 `json:"memory"`
}

func processRow(pid int32, name string, started, timeNow time.Time, rss uint64) Process {
	minutes := int64(max(timeNow.Sub(started), 0) / time.Minute)
	elapsed := fmt.Sprintf("%d分钟", minutes)
	if minutes >= 60 {
		elapsed = fmt.Sprintf("%d小时%d分钟", minutes/60, minutes%60)
	}
	return Process{ID: pid, Name: name, Time: elapsed, Memory: math.Round(float64(rss)*10/(1024*1024)) / 10}
}
