package httpserver

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/0xforee/nas-tools/backend/internal/organization"
)

type transferActivity struct {
	mu     sync.Mutex
	active []*transferRun
	last   string
}
type transferRun struct{ id string }

func (s *transferActivity) begin(id string) func() {
	if s == nil {
		return func() {}
	}
	run := &transferRun{id: id}
	s.mu.Lock()
	s.active = append(s.active, run)
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for i, r := range s.active {
			if r == run {
				s.active = append(s.active[:i], s.active[i+1:]...)
				break
			}
		}
		s.last = id
	}
}
func (s *transferActivity) detail(ctx context.Context, store *organization.Store) (map[string]any, error) {
	s.mu.Lock()
	active := len(s.active)
	id := s.last
	if active > 0 {
		id = s.active[active-1].id
	}
	s.mu.Unlock()
	if store == nil {
		return nil, errors.New("transfer receipts unavailable")
	}
	// After a restart show the most recently created journal, without assuming
	// an interrupted worker is still alive.
	if id == "" {
		var err error
		id, err = store.LatestJobID(ctx)
		if err != nil {
			return nil, err
		}
	}
	if id == "" {
		return map[string]any{"code": 0, "value": 0, "text": "暂无文件转移任务", "enable": false, "state": "idle"}, nil
	}
	job, err := store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	done := 0
	for _, item := range job.Items {
		if item.State == "completed" && item.Reason == "" {
			done++
		}
	}
	value := 0
	if n := len(job.Items); n > 0 {
		value = done * 100 / n
	}
	return map[string]any{"code": 0, "value": value, "text": fmt.Sprintf("当前整理任务已转移 %d/%d 项", done, len(job.Items)), "state": job.State, "enable": active > 0, "active_tasks": active, "job_id": id}, nil
}
