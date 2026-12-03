package httpserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/organization"
)

// Both classic entry points require the external API key, including in mixed
// deployments. Requests carry only a saved ID; directory paths come from SQLite.
func (service siteService) manualDirectorySync(path string, jobs *manualSyncJobs, legacy http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !service.requireSiteAPIKey(w, r) {
			return
		}
		// ServeMux also matches HEAD against GET. A metadata request must never
		// start a background transfer.
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			writeAPIError(w, 405, 405, "请使用 GET 启动目录同步")
			return
		}
		var ids []int64
		if r.URL.Path == "/api/v1/sync/directory/run" {
			id, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("sid")), 10, 64)
			if err != nil || id <= 0 {
				writeAPIError(w, 400, 400, "同步目录编号无效")
				return
			}
			ids = []int64{id}
		}
		options := manualSyncOptionsFrom(r.URL.Query())
		if err := jobs.startDirectory(r.Context(), path, ids, "api-key", options); err != nil {
			if errors.Is(err, errManualRemoteConsent) {
				writeAPIError(w, 409, 409, err.Error())
				return
			}
			if errors.Is(err, organization.ErrSyncNeedsRecognition) {
				if legacy == nil {
					writeAPIError(w, 501, 501, "当前独立服务尚未接管所选目录的识别整理方式")
					return
				}
				legacy.ServeHTTP(w, r)
				return
			}
			writeAPIError(w, 503, 503, "无法启动目录同步，请检查目录配置和数据库")
			return
		}
		message := "执行成功"
		data := map[string]any{}
		if ids == nil {
			message = "服务已启动"
			data["item"] = "sync"
		}
		writeJSON(w, 200, map[string]any{"code": 0, "success": true, "message": message, "data": data})
	}
}

type manualSyncOptions struct {
	ConfirmRemoteExclusive, ConfirmRemoteRecoveryCopy, ConfirmOldExecutorsStopped, ConfirmSourceRemoval bool
}

func manualSyncOptionsFrom(v url.Values) manualSyncOptions {
	return manualSyncOptions{
		ConfirmRemoteExclusive:     v.Get("confirmRemoteExclusive") == "true",
		ConfirmRemoteRecoveryCopy:  v.Get("confirmRemoteRecoveryCopy") == "true",
		ConfirmOldExecutorsStopped: v.Get("confirmOldExecutorsStopped") == "true",
		ConfirmSourceRemoval:       v.Get("confirmSourceRemoval") == "true",
	}
}

func (jobs *manualSyncJobs) startDirectory(ctx context.Context, path string, ids []int64, actor string, options manualSyncOptions) error {
	jobs.mu.RLock()
	if jobs.parent.Err() != nil {
		jobs.mu.RUnlock()
		return jobs.parent.Err()
	}
	var recognition *organization.ManualRecognition
	if jobs.organizer != nil {
		api := *jobs.organizer
		api.manualRemote = &manualRemoteRun{actor: actor, options: options, records: make(map[int64]manualRemoteRecord)}
		recognition = &organization.ManualRecognition{Check: api.checkManualRecognition, Run: api.runManualRecognition}
	}
	err := organization.StartManualSyncRun(ctx, jobs.parent, path, ids, recognition, func(err error) {
		defer jobs.mu.RUnlock()
		if err != nil {
			slog.Error("manual directory synchronization did not finish", "error", err)
		}
	})
	if err != nil {
		jobs.mu.RUnlock()
	}
	return err
}
