package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/systemdiag"
)

var networkTargets = []string{"www.themoviedb.org", "image.tmdb.org", "webservice.fanart.tv", "api.telegram.org", "qyapi.weixin.qq.com", "www.opensubtitles.org"}

func (api systemToolsAPI) diagnostic(ctx context.Context, action string, in io.Reader) (map[string]any, int) {
	switch action {
	case "network_targets":
		return map[string]any{"code": 0, "targets": networkTargets}, 200
	case "version":
		return api.latestRelease(ctx)
	case "net_test":
		raw, err := io.ReadAll(io.LimitReader(in, 8193))
		var target string
		if err != nil || len(raw) > 8192 || json.Unmarshal(raw, &target) != nil {
			return diagnosticError(400, "网络测试地址无效")
		}
		return api.probeNetwork(ctx, target)
	case "get_system_processes":
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		rows, err := systemdiag.Processes(ctx)
		if err != nil {
			return diagnosticError(503, "无法读取系统进程")
		}
		return map[string]any{"code": 0, "data": rows}, 200
	default:
		return diagnosticError(400, "未知诊断操作")
	}
}

func (api systemToolsAPI) diagnosticHandler(auth *nativeAuthentication, action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if action == "version" {
			if _, err := auth.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
				writeAPIError(w, 401, 401, "登录已过期")
				return
			}
		} else if !auth.requirePermission(w, r, "服务") {
			return
		}
		result, status := api.diagnostic(r.Context(), action, r.Body)
		writeJSON(w, status, result)
	}
}

func SystemDiagnosticsCommand(ctx context.Context, path, action string, in io.Reader, out io.Writer) error {
	switch action {
	case "get_system_processes", "network_targets", "version", "net_test":
	default:
		return errors.New("unknown system diagnostic")
	}
	api := systemToolsAPI{config: config.NewStore(path)}
	result, _ := api.diagnostic(ctx, action, in)
	return json.NewEncoder(out).Encode(result)
}
