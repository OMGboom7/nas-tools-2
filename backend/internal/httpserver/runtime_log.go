package httpserver

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/runlog"
)

type runtimeLogAPI struct {
	auth *nativeAuthentication
	log  *runlog.Buffer
}

func (api runtimeLogAPI) authorize(w http.ResponseWriter, r *http.Request) bool {
	if api.auth == nil {
		writeAPIError(w, 503, 503, "日志服务不可用")
		return false
	}
	if _, err := api.auth.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
		writeAPIError(w, 401, 401, "登录状态无效或已过期")
		return false
	}
	if api.log == nil {
		writeAPIError(w, 503, 503, "日志服务不可用")
		return false
	}
	return true
}

func (api runtimeLogAPI) snapshot(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !api.authorize(w, r) {
		return
	}
	rows, _ := api.log.Since(0, r.URL.Query().Get("source"))
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": rows})
}

func (api runtimeLogAPI) stream(w http.ResponseWriter, r *http.Request) {
	if !api.authorize(w, r) {
		return
	}
	_, ok := w.(http.Flusher)
	if !ok {
		writeAPIError(w, 503, 503, "当前连接不支持日志流")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	source := r.URL.Query().Get("source")
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var cursor uint64
	controller := http.NewResponseController(w)
	for {
		rows, next := api.log.Since(cursor, source)
		for i := range rows {
			// Classic clients insert these two fields into an HTML table.
			rows[i].Source = html.EscapeString(rows[i].Source)
			rows[i].Text = html.EscapeString(rows[i].Text)
		}
		body, err := json.Marshal(rows)
		if err != nil {
			return
		}
		_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err = fmt.Fprintf(w, "data: %s\n\n", body); err != nil {
			return
		}
		if err := controller.Flush(); err != nil {
			return
		}
		_ = controller.SetWriteDeadline(time.Time{})
		cursor = next
		select {
		case <-r.Context().Done():
			return
		case <-api.log.Done():
			return
		case <-tick.C:
			if _, err := api.auth.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
				return
			}
		}
	}
}
