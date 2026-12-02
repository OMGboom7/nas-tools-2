package httpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/mediaserver"
)

func mediaActivity(ctx context.Context, store *config.Store, transport http.RoundTripper) ([]mediaserver.Activity, error) {
	settings, err := store.Snapshot()
	if err != nil {
		return nil, err
	}
	client, _, _, err := configuredMediaClient(settings, transport)
	if err != nil {
		return nil, err
	}
	return client.Activity(ctx, 30)
}

func MediaActivityCommand(ctx context.Context, path string, out io.Writer) error {
	items, err := mediaActivity(ctx, config.NewStore(path), http.DefaultTransport)
	if err != nil {
		items = []mediaserver.Activity{}
	}
	return json.NewEncoder(out).Encode(map[string]any{"code": 0, "result": items})
}

func (service dashboardService) serveActivity(w http.ResponseWriter, r *http.Request) {
	if service.auth == nil || service.config == nil {
		writeAPIError(w, 503, 503, "媒体服务器配置不可用")
		return
	}
	if _, err := service.auth.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
		writeAPIError(w, 401, 401, "登录状态无效或已过期")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	items, err := mediaActivity(r.Context(), service.config, service.client.Transport)
	// Original clients expect an empty list on connection or configuration failure.
	if err != nil {
		if r.URL.Path == "/api/v1/dashboard/activity" {
			writeAPIError(w, 502, 502, "无法读取媒体服务器播放记录")
			return
		}
		items = []mediaserver.Activity{}
	}
	switch r.URL.Path {
	case "/do":
		writeJSON(w, 200, map[string]any{"code": 0, "result": items})
	default:
		writeJSON(w, 200, map[string]any{"code": 0, "success": true, "message": "", "data": map[string]any{"result": items}})
	}
}
