package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/organization"
)

type manualServiceAPI struct {
	auth       *nativeAuthentication
	search     *subscriptionSearchRunner
	jobs       *manualSyncJobs
	configPath string
}

func (api manualServiceAPI) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims, err := api.auth.service.VerifyToken(r.Header.Get("Authorization"))
	if err != nil {
		writeAPIError(w, 401, 401, "登录状态无效或已过期")
		return
	}
	if !api.auth.service.IsAdministrator(claims.Username) {
		writeAPIError(w, 403, 403, "仅管理员可以启动服务")
		return
	}
	var in struct {
		Item string
		manualDownloadOptions
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	web := r.URL.Path == "/do"
	if web {
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, 400, 400, "服务名称无效")
			return
		}
	} else {
		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaType == "multipart/form-data" {
			err = r.ParseMultipartForm(8 << 10)
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
		} else {
			err = r.ParseForm()
		}
		if err != nil {
			writeAPIError(w, 400, 400, "服务请求无效")
			return
		}
		in.Item = r.PostForm.Get("item")
		in.manualSyncOptions = manualSyncOptionsFrom(r.PostForm)
		in.ConfirmPauseTasks = r.PostForm.Get("confirmPauseTasks") == "true"
		in.ConfirmTaskRemoval = r.PostForm.Get("confirmTaskRemoval") == "true"
		in.ConfirmExclusiveLabels = r.PostForm.Get("confirmExclusiveLabels") == "true"
		in.ConfirmOmitted = r.PostForm.Get("confirmOmitted") == "true"
	}
	if r.URL.Path == "/api/v1/organization/downloads/run" {
		in.Item = "pttransfer"
	}
	if failure := api.start(r.Context(), in.Item, claims.Username, in.manualDownloadOptions); failure != nil {
		writeAPIError(w, failure.status, failure.status, failure.message)
		return
	}
	if web {
		writeJSON(w, 200, map[string]any{"retmsg": "服务已启动", "item": in.Item})
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "message": "服务已启动", "data": map[string]string{"item": in.Item}})
}

func (api manualServiceAPI) start(ctx context.Context, item, actor string, options manualDownloadOptions) *recognitionFailure {
	switch item {
	case "sync":
		err := api.jobs.startDirectory(ctx, api.configPath, nil, actor, options.manualSyncOptions)
		if errors.Is(err, errManualRemoteConsent) {
			return &recognitionFailure{409, err.Error()}
		}
		if errors.Is(err, organization.ErrSyncNeedsRecognition) {
			return &recognitionFailure{501, "当前独立服务尚未接管所选目录的识别整理方式"}
		}
		if err != nil {
			return &recognitionFailure{503, "无法启动目录同步，请检查目录配置和数据库"}
		}
		return nil
	case "pttransfer":
		return api.jobs.startDownloadTransfer(ctx, actor, options)
	case "rssdownload", "subscribe_search_all":
	default:
		return &recognitionFailure{400, "未知的服务名称"}
	}

	// The worker belongs to the process after admission, including while its
	// HTTP client disconnects. Shutdown cancels it and joins via manualJobs.
	api.jobs.mu.RLock()
	parent := api.jobs.parent
	if parent.Err() != nil || api.search.planner.search == nil {
		api.jobs.mu.RUnlock()
		return &recognitionFailure{503, "订阅服务不可用"}
	}
	if item == "rssdownload" {
		feeds := api.search.feeds
		release, failure := feeds.acquireScan(ctx)
		if failure != nil {
			api.jobs.mu.RUnlock()
			return failure
		}
		go func() {
			defer api.jobs.mu.RUnlock()
			defer release()
			runCtx, cancel := context.WithTimeout(parent, 5*time.Minute)
			defer cancel()
			result, failure := feeds.scan(runCtx)
			if failure != nil {
				slog.Warn("manual subscription RSS scan failed", "status", failure.status)
				return
			}
			slog.Info("manual subscription RSS scan finished", "subscriptions", result.Subscriptions, "failed", result.Failed)
		}()
		return nil
	}
	if !api.search.batchMu.TryLock() {
		api.jobs.mu.RUnlock()
		return &recognitionFailure{409, "订阅搜索正在运行"}
	}
	groups, err := api.search.searchBatchGroups(ctx, []string{"R"})
	if err != nil {
		api.search.batchMu.Unlock()
		api.jobs.mu.RUnlock()
		return &recognitionFailure{503, "无法读取订阅搜索队列"}
	}
	go func() {
		defer api.jobs.mu.RUnlock()
		defer api.search.batchMu.Unlock()
		api.search.runSearchGroups(parent, groups, nil)
	}()
	return nil
}
