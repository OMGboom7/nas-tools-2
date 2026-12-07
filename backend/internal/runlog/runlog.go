// Package runlog retains recent application messages for authenticated web clients.
package runlog

import (
	"context"
	"log/slog"
	"path"
	"runtime"
	"strings"
	"sync"
)

const capacity = 200

type Entry struct {
	Time   string `json:"time"`
	Level  string `json:"level"`
	Source string `json:"source"`
	Text   string `json:"text"`
}

type Buffer struct {
	done chan struct{}
	mu   sync.Mutex
	rows [capacity]Entry
	end  uint64
}

func New() *Buffer                      { return &Buffer{done: make(chan struct{})} }
func (b *Buffer) Done() <-chan struct{} { return b.done }
func (b *Buffer) Close()                { close(b.done) }

func (b *Buffer) Since(cursor uint64, source string) ([]Entry, uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.end > capacity && cursor < b.end-capacity {
		cursor = b.end - capacity
	}
	rows := make([]Entry, 0)
	for ; cursor < b.end; cursor++ {
		row := b.rows[cursor%capacity]
		if source == "" || row.Source == source {
			rows = append(rows, row)
		}
	}
	return rows, b.end
}

type handler struct {
	slog.Handler
	buffer *Buffer
}

func (b *Buffer) Capture(output slog.Handler) slog.Handler { return handler{output, b} }

func (h handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return h.buffer.Capture(h.Handler.WithAttrs(attrs))
}
func (h handler) WithGroup(name string) slog.Handler {
	return h.buffer.Capture(h.Handler.WithGroup(name))
}

func (h handler) Handle(ctx context.Context, record slog.Record) error {
	// Error attributes, paths, request arguments and third-party log output
	// belong to the operator's log. The web feed carries application messages.
	if record.Level >= slog.LevelInfo && record.Message != "HTTP request" && record.PC != 0 {
		frames := runtime.CallersFrames([]uintptr{record.PC})
		frame, _ := frames.Next()
		if strings.HasPrefix(frame.Function, "github.com/0xforee/nas-tools/backend/") || strings.HasPrefix(frame.Function, "main.") {
			source := strings.TrimSuffix(path.Base(frame.File), ".go")
			if source == "main" || source == "lifecycle" || source == "server" {
				source = "System"
			}
			message := record.Message
			if prefix, rest, ok := strings.Cut(strings.TrimPrefix(message, "【"), "】"); strings.HasPrefix(message, "【") && ok && len(prefix) > 0 && len(prefix) <= 96 {
				source, message = prefix, rest
			}
			if len(message) > 4096 {
				message = message[:4096]
				message = strings.ToValidUTF8(message, "") + "…"
			}
			h.buffer.mu.Lock()
			h.buffer.rows[h.buffer.end%capacity] = Entry{record.Time.Local().Format("15:04:05"), record.Level.String(), source, message}
			h.buffer.end++
			h.buffer.mu.Unlock()
		}
	}
	return h.Handler.Handle(ctx, record)
}
