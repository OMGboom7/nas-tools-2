package httpserver

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/0xforee/nas-tools/backend/internal/organization"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// File-manager-only roots do not grant transfer or remote storage access.
func (api organizationAPI) localFileRoots() ([]organizationRoot, error) {
	cfg, err := api.service.configStore.Snapshot()
	if err != nil {
		return nil, err
	}
	media := objectValue(cfg["media"])
	items := []organizationRoot{}
	seen := map[string]bool{}
	for _, group := range []struct{ key, label string }{
		{"media_default_path", "文件管理默认目录"}, {"unknown_path", "未识别目录"},
	} {
		if media[group.key] == "/" {
			continue
		}
		paths, err := mediaLibraryPaths(media, group.key)
		if err != nil {
			return nil, err
		}
		for _, p := range paths {
			if seen[p] {
				continue
			}
			seen[p] = true
			items = append(items, organizationRoot{ID: subscriptionResourceKey("file:" + p), Path: p, Label: group.label})
		}
	}
	return items, nil
}

func (api organizationAPI) fileRoots(ctx context.Context) ([]organizationRoot, error) {
	roots, err := api.roots(ctx)
	if err != nil {
		return nil, err
	}
	items, err := api.localFileRoots()
	if err != nil {
		return nil, err
	}
	items = append(items, roots.Sources...)
	items = append(items, roots.Targets...)
	result := []organizationRoot{}
	seen := map[string]bool{}
	for _, item := range items {
		if !seen[item.Path] {
			result = append(result, item)
			seen[item.Path] = true
		}
	}
	return result, nil
}

func filePathWithin(p, base string) bool {
	fold := func(s string) string { return cases.Fold().String(norm.NFD.String(s)) }
	p, base = fold(p), fold(base)
	return p == base || strings.HasPrefix(p, base+"/")
}

func (api organizationAPI) renameMediaFile(ctx context.Context, fields map[string]any) (string, error) {
	absolute, _ := fields["path"].(string)
	name, _ := fields["name"].(string)
	if !filepath.IsAbs(absolute) || filepath.Clean(absolute) != absolute || filepath.Base(name) != name || !mediaRemovalRelative(name) {
		return "", organization.ErrPath
	}
	items, err := api.fileRoots(ctx)
	if err != nil {
		return "", err
	}
	var selected organizationRoot
	var relative string
	best := 0
	protected := []string{}
	for _, item := range items {
		aliases := []string{item.Path}
		if resolved, err := filepath.EvalSymlinks(item.Path); err == nil && resolved != item.Path {
			aliases = append(aliases, resolved)
		}
		for _, base := range aliases {
			protected = append(protected, base)
			if strings.HasPrefix(absolute, base+"/") && len(base) > best {
				selected, relative, best = item, strings.TrimPrefix(absolute, base+"/"), len(base)
			}
		}
	}
	if selected.ID == "" || !mediaRemovalRelative(relative) {
		return "", organization.ErrPath
	}
	root, err := libraryRootSnapshot(selected)
	if err != nil {
		return "", err
	}
	source := filepath.Join(root.Path, relative)
	target := filepath.Join(filepath.Dir(source), name)
	configDir := filepath.Dir(api.service.databasePath)
	if real, err := filepath.EvalSymlinks(configDir); err == nil {
		configDir = real
	}
	for _, p := range []string{absolute, filepath.Join(filepath.Dir(absolute), name), source, target} {
		for _, base := range protected {
			if filePathWithin(base, p) {
				return "", organization.ErrPath
			}
		}
		if filePathWithin(configDir, root.Path) && (filePathWithin(p, configDir) || filePathWithin(configDir, p)) {
			return "", organization.ErrPath
		}
	}
	if err := organization.RenameMediaFile(ctx, api.service.databasePath, root, selected.Path, relative, name); err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(absolute), name), nil
}

func fileOperationError(err error) (int, string) {
	switch {
	case errors.Is(err, fs.ErrExist):
		return 409, "同名文件或目录已存在"
	case errors.Is(err, organization.ErrClaimed):
		return 409, "整理或删除任务仍在使用这个路径"
	case errors.Is(err, fs.ErrNotExist):
		return 404, "文件或目录不存在"
	case errors.Is(err, organization.ErrPath), errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.ELOOP), errors.Is(err, syscall.ENAMETOOLONG):
		return 400, "请选择配置目录内的文件，并使用单个有效名称"
	case errors.Is(err, fs.ErrPermission):
		return 403, "服务没有操作此目录的权限"
	default:
		return 500, "文件操作失败，请检查目录及任务状态"
	}
}

func (api organizationAPI) serveFileRename(w http.ResponseWriter, r *http.Request) {
	if !api.authorize(w, r) {
		return
	}
	fields, err := decodeBrushFields(http.MaxBytesReader(w, r.Body, 16384))
	if err != nil {
		writeAPIError(w, 400, 400, "重命名参数无效")
		return
	}
	path, err := api.renameMediaFile(r.Context(), fields)
	if err != nil {
		status, msg := fileOperationError(err)
		writeAPIError(w, status, status, msg)
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": map[string]string{"path": path}})
}

func (api organizationAPI) serveFileBrowser(w http.ResponseWriter, r *http.Request) {
	if !api.authorize(w, r) {
		return
	}
	items, err := api.fileRoots(r.Context())
	if err != nil {
		writeAPIError(w, 503, 503, "配置目录读取失败")
		return
	}
	id := r.URL.Query().Get("root")
	if id == "" {
		writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": items})
		return
	}
	for _, item := range items {
		if item.ID != id {
			continue
		}
		root, err := libraryRootSnapshot(item)
		if err == nil {
			entries, browseErr := organization.RecoveryBrowse(r.Context(), organization.RecoveryScope{Root: root, ConfigDigest: organization.Digest(item)}, r.URL.Query().Get("path"), nil)
			if browseErr == nil {
				writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": entries})
				return
			}
			err = browseErr
		}
		status, msg := fileOperationError(err)
		writeAPIError(w, status, status, msg)
		return
	}
	writeAPIError(w, 404, 404, "目录配置已变更")
}
