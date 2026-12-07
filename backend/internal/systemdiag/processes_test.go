package systemdiag

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

func TestProcessRowKeepsDaysAndRoundsMemory(t *testing.T) {
	now := time.Unix(1800000000, 0)
	row := processRow(15, "test", now.Add(-25*time.Hour-12*time.Minute), now, 1<<20+1<<19)
	if row.Time != "25小时12分钟" || row.Memory != 1.5 {
		t.Fatal(row)
	}
	if row := processRow(20, "future", now.Add(time.Minute), now, 0); row.Time != "0分钟" {
		t.Fatal(row)
	}
}

func TestProcessListContainsSelf(t *testing.T) {
	rows, err := Processes(context.Background())
	if errors.Is(err, os.ErrPermission) {
		t.Skip("process table is restricted by the operating system")
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID != int32(os.Getpid()) {
			continue
		}
		if row.Name == "" || row.Time == "" || row.Memory <= 0 {
			t.Fatal("self process metadata incomplete")
		}
		b, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		fields := map[string]any{}
		if err = json.Unmarshal(b, &fields); err != nil || len(fields) != 4 {
			t.Fatal("unexpected process fields")
		}
		return
	}
	t.Fatal("test process absent from visible process table")
}
