package runlog

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRunLogRetainsRecentPublicMessages(t *testing.T) {
	buffer := New()
	var output bytes.Buffer
	logger := slog.New(buffer.Capture(slog.NewTextHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))).WithGroup("worker").With("token", "private-value")
	logger.Debug("debug")
	logger.Info("HTTP request")
	for i := 0; i < 205; i++ {
		logger.Info(fmt.Sprintf("【扫描】条目 %d", i))
	}
	rows, cursor := buffer.Since(0, "扫描")
	if len(rows) != 200 || rows[0].Text != "条目 5" || rows[199].Text != "条目 204" || cursor != 205 || !strings.Contains(output.String(), "private-value") {
		t.Fatalf("unexpected retained records or output: count=%d cursor=%d", len(rows), cursor)
	}
	logger.Warn("【同步】"+strings.Repeat("片", 1500), "error", "unpublished detail")
	other, end := buffer.Since(cursor, "扫描")
	if len(other) != 0 || end != 206 {
		t.Fatalf("filtered: %d, %d", len(other), end)
	}
	fresh, _ := buffer.Since(cursor, "同步")
	if len(fresh) != 1 || !utf8.ValidString(fresh[0].Text) || !strings.HasSuffix(fresh[0].Text, "…") || fresh[0].Level != "WARN" || len(fresh[0].Time) != 8 {
		t.Fatal("truncated message did not retain expected fields")
	}
}
