package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/remotestore"
)

// Both classic entry points require the external API key, including in mixed
// deployments. Requests carry only a saved ID; directory paths come from SQLite.
func (service siteService) manualDirectorySync(path string, jobs *manualSyncJobs) http.HandlerFunc {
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
			f := directoryRunFailure(err)
			writeAPIError(w, f.status, f.status, f.message)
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
	recognition := jobs.organizer.manualRecognition(actor, options)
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

func (api *organizationAPI) manualRecognition(actor string, opts manualSyncOptions) *organization.ManualRecognition {
	if api == nil || api.jobs == nil {
		return nil
	}
	run := *api
	run.manualRemote = &manualRemoteRun{actor: actor, options: opts, records: make(map[int64]manualRemoteRecord)}
	return &organization.ManualRecognition{Check: run.checkManualRecognition, Run: run.runManualRecognition}
}

func directoryRunFailure(err error) *recognitionFailure {
	switch {
	case errors.Is(err, errManualRemoteConsent):
		return &recognitionFailure{409, err.Error()}
	case errors.Is(err, organization.ErrNotFound):
		return &recognitionFailure{404, "所选目录配置已不存在，请刷新列表"}
	case errors.Is(err, organization.ErrSyncNeedsRecognition):
		return &recognitionFailure{501, "当前服务不支持所选目录的识别整理方式，请检查转移方式和存储配置"}
	default:
		return &recognitionFailure{503, "无法启动目录同步，请检查目录配置和数据库"}
	}
}

type directoryRunRequest struct {
	SID json.RawMessage `json:"sid"`
	manualSyncOptions
}

func (q directoryRunRequest) ids(classic bool) ([]int64, error) {
	if classic && (len(q.SID) == 0 || string(q.SID) == "null" || string(q.SID) == `""`) {
		return nil, nil
	}
	var values []json.RawMessage
	if len(q.SID) > 0 && q.SID[0] == '[' {
		if err := json.Unmarshal(q.SID, &values); err != nil {
			return nil, err
		}
	} else {
		values = []json.RawMessage{q.SID}
	}
	if len(values) == 0 {
		if classic {
			return nil, nil
		}
		return nil, organization.ErrState
	}
	ids := make([]int64, 0, len(values))
	for _, value := range values {
		var num json.Number
		if err := json.Unmarshal(value, &num); err != nil {
			return nil, err
		}
		id, err := syncConfigID(num.String())
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (api manualServiceAPI) selectedDirectories(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims, err := api.auth.service.VerifyToken(r.Header.Get("Authorization"))
	if err != nil {
		writeAPIError(w, 401, 401, "登录已过期")
		return
	}
	if !api.auth.service.IsAdministrator(claims.Username) {
		writeAPIError(w, 403, 403, "仅管理员可以启动目录同步")
		return
	}
	var input directoryRunRequest
	if !decodeOrganizationRequest(w, r, &input, "目录同步请求无效") {
		return
	}
	ids, err := input.ids(r.URL.Path == "/do")
	if err != nil {
		writeAPIError(w, 400, 400, "请选择有效的目录编号")
		return
	}
	if err := api.jobs.startDirectory(r.Context(), api.configPath, ids, claims.Username, input.manualSyncOptions); err != nil {
		f := directoryRunFailure(err)
		writeAPIError(w, f.status, f.status, f.message)
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "msg": "已启动所选目录的同步", "success": true})
}

// In mixed deployments the manual runner owns a journal independently of
// the optional automatic monitor. A single run has the same file receipts as
// the standalone service and never delegates recognition to another process.
func newDirectoryOrganizer(cfg config.Config, s subscriptionService, store *organization.Store) organizationAPI {
	return organizationAPI{service: s, jobs: store, records: store, pureGo: cfg.DisableLegacy,
		recognition: mediaNameAPI{service: s, categories: mediaCategoryAPI{config: s.configStore, configPath: cfg.ApplicationConfigPath, defaultPath: cfg.DefaultCategoryPath}},
		rclone:      remotestore.Factory{ConfigFile: cfg.RcloneConfigFile, Binary: cfg.RcloneBinary},
		minio:       remotestore.Factory{Driver: "minio", ConfigFile: cfg.MinioConfigFile, CAFile: cfg.MinioCAFile}}
}

// DirectoryRunCommand acknowledges admission before waiting for the entire
// batch, so old web callers can respond while scheduled callers join the run.
func DirectoryRunCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	var request struct {
		directoryRunRequest
		AllEnabled bool `json:"allEnabled"`
	}
	d := json.NewDecoder(in)
	d.DisallowUnknownFields()
	if d.Decode(&request) != nil || d.Decode(new(any)) != io.EOF {
		return organization.ErrState
	}
	var ids []int64
	var err error
	if request.AllEnabled {
		if len(request.SID) != 0 {
			return organization.ErrState
		}
	} else if ids, err = request.ids(false); err != nil {
		return err
	}
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	cfg.ApplicationConfigPath = path
	return withMediaCatalog(path, func(catalog mediaTitleCatalog) error {
		s := catalog.service
		s.downloaders, err = downloaderconfig.Open(s.databasePath)
		if err != nil {
			return err
		}
		defer s.downloaders.Close()
		store, err := organization.OpenStore(s.databasePath)
		if err != nil {
			return err
		}
		defer store.Close()
		api := newDirectoryOrganizer(cfg, s, store)
		done := make(chan error, 1)
		err = organization.StartManualSyncRun(ctx, ctx, path, ids, api.manualRecognition("manual-directory-sync", request.manualSyncOptions), func(e error) { done <- e })
		if err != nil {
			f := directoryRunFailure(err)
			return json.NewEncoder(out).Encode(map[string]any{"code": f.status, "msg": f.message})
		}
		writeErr := json.NewEncoder(out).Encode(map[string]any{"code": 0, "msg": "目录同步已启动"})
		if err := <-done; err != nil {
			return err
		}
		return writeErr
	})
}
