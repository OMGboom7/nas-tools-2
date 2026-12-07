package httpserver

import (
	"fmt"
	"sync"
	"time"
)

// Keep only a count and the outcome of the latest group of overlapping searches
// for each account. Never retain keywords, resources or authorization tokens.
type searchActivity struct {
	mu      sync.Mutex
	entries map[string]searchActivityEntry
}
type searchActivityEntry struct {
	active, finished, failed int
	updated                  time.Time
}

func (s *searchActivity) begin(owner string) func(bool) {
	if s == nil {
		return func(bool) {}
	}
	s.mu.Lock()
	if s.entries == nil {
		s.entries = make(map[string]searchActivityEntry)
	}
	now := time.Now()
	for k, v := range s.entries {
		if v.active == 0 && now.Sub(v.updated) > time.Hour {
			delete(s.entries, k)
		}
	}
	entry := s.entries[owner]
	if entry.active == 0 {
		entry = searchActivityEntry{}
	}
	entry.active++
	s.entries[owner] = entry
	s.mu.Unlock()
	return func(success bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		e := s.entries[owner]
		e.active--
		e.finished++
		if !success {
			e.failed++
		}
		e.updated = time.Now()
		s.entries[owner] = e
	}
}
func (s *searchActivity) detail(owner string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[owner]
	if e.active == 0 && time.Since(e.updated) > time.Hour {
		e = searchActivityEntry{}
	}
	value := 0
	state, message := "idle", "暂无当前账户的搜索任务"
	switch {
	case e.active > 0:
		state, message = "running", fmt.Sprintf("正在搜索，进行中 %d 项，已结束 %d 项", e.active, e.finished)
	case e.failed > 0:
		state, message = "failed", fmt.Sprintf("搜索已结束，%d 项中有 %d 项失败", e.finished, e.failed)
	case e.finished > 0:
		state, message, value = "completed", "搜索已完成", 100
	}
	return map[string]any{"code": 0, "value": value, "text": message, "enable": e.active > 0, "state": state, "indeterminate": e.active > 0}
}
