package httpserver

import (
	"context"
	"net/http"
	"path/filepath"

	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/remotestore"
)

// A classic selection names objects, but carries no content-read or permanent
// deletion consent. Returning it does not open the files or save a batch.
func (api *organizationAPI) mediaRemovalCommand(history bool, stage string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !api.jobsAuthorized(w, r) {
			return
		}
		r.Header.Set("Content-Type", "application/json")
		var in mediaRemovalInput
		var ok bool
		if history {
			in, ok = decodeLegacyMediaRemoval(w, r)
		} else {
			in, ok = api.decodeCompatMediaFiles(w, r)
		}
		if !ok {
			return
		}
		if _, err := mediaRemovalIDs(in); err != nil {
			writeAPIError(w, 400, 400, "请选择有效的历史编号或配置目录内的文件")
			return
		}
		if history && len(in.HistoryIDs) == 0 || !history && (len(in.HistoryIDs) > 0 || in.Flag != "") {
			writeAPIError(w, 400, 400, "操作与删除范围不匹配")
			return
		}
		action := stage
		if action == "" {
			action = r.URL.Query().Get("stage")
		}
		switch action {
		case "", "select":
			if in.Paths == nil {
				in.Paths = []mediaRemovalPath{}
			}
			if in.HistoryIDs == nil {
				in.HistoryIDs = []string{}
			}
			code := 0
			status := http.StatusOK
			if action == "" {
				code = http.StatusConflict
				status = http.StatusConflict
			}
			writeJSON(w, status, map[string]any{"code": code, "success": code == 0, "message": "已选择范围，请在删除审核中预览并确认", "data": map[string]any{"paths": in.Paths, "historyIds": in.HistoryIDs, "flag": in.Flag}})
		case "preview":
			api.mediaRemovalPreviewInput(w, r, in)
		case "save":
			api.mediaRemovalCreateInput(w, r, in)
		default:
			writeAPIError(w, 400, 400, "未知的删除操作阶段")
		}
	}
}

func (api *organizationAPI) mediaRemovalRoots(ctx context.Context, driver string) ([]organizationRoot, error) {
	roots, err := api.roots(ctx)
	if err != nil {
		return nil, err
	}
	items := append(roots.Sources, roots.Targets...)
	if driver != "" {
		return items, nil
	}
	extra, err := api.localFileRoots()
	if err != nil {
		return nil, err
	}
	return append(items, extra...), nil
}

func (api *organizationAPI) mediaRemovalScope(ctx context.Context, id, driver string) (organization.RecoveryScope, *remotestore.Client, error) {
	if driver == "" {
		extra, err := api.localFileRoots()
		if err != nil {
			return organization.RecoveryScope{}, nil, err
		}
		for _, item := range extra {
			if item.ID != id {
				continue
			}
			root, err := libraryRootSnapshot(item)
			if err != nil || root.Path == "/" {
				return organization.RecoveryScope{}, nil, organization.ErrPath
			}
			root.Kind = "file-manager"
			cfg, err := api.service.configStore.Snapshot()
			if err != nil {
				return organization.RecoveryScope{}, nil, err
			}
			return organization.RecoveryScope{Root: root, ConfigDigest: organization.Digest(cfg)}, nil, nil
		}
	}
	return api.recoveryScope(ctx, id, driver)
}

// Apply the same boundary to the explicit files and the parents added by
// cleanup. An administrator can configure a broad file-browser starting folder.
func (api *organizationAPI) removalBoundary(ctx context.Context) (func(organization.RecoveryDefinition) error, error) {
	items, err := api.mediaRemovalRoots(ctx, "")
	if err != nil {
		return nil, err
	}
	aliases := removalAliases(items, "")
	configDir := filepath.Dir(api.service.databasePath)
	if resolved, err := filepath.EvalSymlinks(configDir); err == nil {
		configDir = resolved
	}
	return func(d organization.RecoveryDefinition) error {
		if d.Scope.Remote != nil {
			return nil
		}
		p := filepath.Join(d.Scope.Root.Path, d.Path)
		if filePathWithin(configDir, p) || filePathWithin(configDir, d.Scope.Root.Path) && filePathWithin(p, configDir) {
			return organization.ErrPath
		}
		for _, root := range aliases {
			if filePathWithin(root.Path, p) {
				return organization.ErrPath
			}
		}
		return nil
	}, nil
}
