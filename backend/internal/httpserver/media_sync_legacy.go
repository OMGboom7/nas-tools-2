package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/mediaserver"
	"github.com/0xforee/nas-tools/backend/internal/mediasync"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

// Hold the read lock until the collector releases its database and file lock.
// Shutdown cancels the parent and waits for admitted collectors to finish.
type manualSyncJobs struct {
	recognition *organization.ManualRecognition
	parent      context.Context
	mu          sync.RWMutex
}

var errMissingSyncSelection = errors.New("请先选择要同步的媒体库")

type legacySyncRequest struct {
	Libraries []string `json:"librarys"`
}

func readLegacySyncRequest(w http.ResponseWriter, r *http.Request) (legacySyncRequest, error) {
	var input legacySyncRequest
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if r.URL.Path == "/do" || mediaType == "application/json" {
		raw, err := io.ReadAll(r.Body)
		if err != nil || len(raw) > 0 && json.Unmarshal(raw, &input) != nil {
			return input, errors.New("媒体库选择格式无效")
		}
		return input, nil
	}
	if err := r.ParseForm(); err != nil {
		return input, err
	}
	values := r.PostForm["librarys"]
	if len(values) == 0 {
		values = r.PostForm["librarys[]"]
	}
	if len(values) == 1 && strings.HasPrefix(strings.TrimSpace(values[0]), "[") {
		err := json.Unmarshal([]byte(values[0]), &input.Libraries)
		return input, err
	}
	input.Libraries = values
	return input, nil
}

func (api mediaSyncAPI) beginLegacySync(ctx context.Context, actor string, input legacySyncRequest) (mediasync.Activity, *mediaserver.Client, string, error) {
	var activity mediasync.Activity
	libraries := input.Libraries
	if libraries == nil {
		raw, err := api.system.Get(ctx, "SyncLibrary")
		if err != nil {
			return activity, nil, "", err
		}
		if json.Unmarshal([]byte(raw), &libraries) != nil || libraries == nil {
			return activity, nil, "", errMissingSyncSelection
		}
	}
	client, kind, username, digest, err := api.connection()
	if err != nil {
		return activity, nil, "", err
	}
	if err = api.store.RecoverInterrupted(ctx, time.Now()); err != nil {
		return activity, nil, "", err
	}
	activity, err = api.store.BeginManual(ctx, kind, digest, actor, libraries, time.Now())
	if err == nil && input.Libraries != nil {
		raw, _ := json.Marshal(libraries)
		if err = api.system.Set(ctx, "SyncLibrary", string(raw)); err != nil {
			_ = api.store.FailManual(context.WithoutCancel(ctx), activity.ID, "failed", "无法保存媒体库选择", time.Now())
		}
	}
	return activity, client, username, err
}

func (api mediaSyncAPI) compatSyncStart(w http.ResponseWriter, r *http.Request) {
	actor, ok := api.authorizeCompat(w, r)
	if !ok {
		return
	}
	input, err := readLegacySyncRequest(w, r)
	if err != nil {
		writeAPIError(w, 400, 400, "媒体库选择格式无效")
		return
	}
	jobs := api.manualJobs
	jobs.mu.RLock()
	if jobs.parent.Err() != nil {
		jobs.mu.RUnlock()
		writeAPIError(w, 503, 503, "同步服务正在关闭")
		return
	}
	guard, err := api.syncLocks.AcquireJob(r.Context(), "media-library-sync")
	if err != nil {
		jobs.mu.RUnlock()
		writeOrganizationError(w, err)
		return
	}
	activity, client, username, err := api.beginLegacySync(r.Context(), actor, input)
	if err != nil {
		guard.Close()
		jobs.mu.RUnlock()
		if errors.Is(err, errMissingSyncSelection) || errors.Is(err, mediasync.ErrSnapshot) {
			writeAPIError(w, 400, 400, "请检查要同步的媒体库选择")
		} else {
			writeAPIError(w, 503, 503, "无法启动同步，请检查媒体服务器配置和数据库")
		}
		return
	}
	token := r.Header.Get("Authorization")
	go func() {
		defer jobs.mu.RUnlock()
		defer guard.Close()
		ctx, cancel := context.WithTimeout(jobs.parent, 10*time.Minute)
		defer cancel()
		api.collectManual(ctx, activity, client, username, token)
	}()
	if r.URL.Path == "/do" {
		writeJSON(w, 200, map[string]any{"code": 0})
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "message": "", "data": map[string]any{}})
}

// MediaSyncCommand is the collector used by the old scheduler and Flask UI.
// It shares the cross-process lock, receipts and atomic publication with HTTP.
func MediaSyncCommand(ctx context.Context, path string, input io.Reader, out io.Writer) error {
	raw, err := io.ReadAll(io.LimitReader(input, (64<<10)+1))
	var request legacySyncRequest
	if err != nil || len(raw) > 64<<10 || len(raw) > 0 && json.Unmarshal(raw, &request) != nil {
		return errors.New("invalid library selection")
	}
	app := config.Application{Path: path}
	system, err := systemconfig.Open(app.UserDatabasePath())
	if err != nil {
		return err
	}
	defer system.Close()
	locks, err := organization.OpenJobLocks(app.UserDatabasePath())
	if err != nil {
		return err
	}
	guard, err := locks.AcquireJob(ctx, "media-library-sync")
	if err != nil {
		return err
	}
	defer guard.Close()
	store, err := mediasync.Open(filepath.Join(app.DataDirectory(), "media.db"))
	if err != nil {
		return err
	}
	defer store.Close()
	encoder := json.NewEncoder(out)
	api := mediaSyncAPI{progressOutput: func(p mediaserver.SyncProgress) error { return encoder.Encode(p) }, config: config.NewStore(path), system: system, store: store, transport: http.DefaultTransport}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	activity, client, username, err := api.beginLegacySync(ctx, "legacy", request)
	if err != nil {
		return err
	}
	result, _, err := api.collectManual(ctx, activity, client, username, "")
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
