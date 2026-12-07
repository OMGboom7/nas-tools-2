package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
)

var libraryDirectoryKeys = []string{"movie_path", "tv_path", "anime_path", "unknown_path"}

// The REST API historically accepted both query and form parameters.
func directoryFields(r *http.Request) (map[string]any, error) {
	if r.URL.Path == "/do" {
		return decodeBrushFields(r.Body)
	}
	if err := r.ParseForm(); err != nil {
		return nil, err
	}
	fields := map[string]any{}
	for _, key := range []string{"dir", "filter", "key", "oper", "value", "replace_value"} {
		fields[key] = r.Form.Get(key)
	}
	return fields, nil
}

func updateLibraryDirectory(store *config.Store, fields map[string]any) error {
	key, _ := fields["key"].(string)
	op, _ := fields["oper"].(string)
	value, _ := fields["value"].(string)
	replacement, ok := fields["replace_value"].(string)
	if !ok && fields["replace_value"] != nil {
		return errors.New("替换目录无效")
	}
	key = strings.TrimSpace(key)
	if key != "app.media_paths" && (!strings.HasPrefix(key, "media.") || !slices.Contains(libraryDirectoryKeys, strings.TrimPrefix(key, "media."))) {
		return errors.New("目录配置键无效")
	}
	if strings.TrimSpace(value) == "" || strings.ContainsAny(value+replacement, "\x00\r\n") {
		return errors.New("目录值无效")
	}
	return store.UpdateDirectory(strings.TrimSpace(op), key, value, replacement)
}

func (api configurationAPI) listDirectories(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !api.requireAdministrator(w, r) {
		return
	}
	dirs, err := libraryDirectories(api.store)
	if err != nil {
		writeAPIError(w, 500, 1, "目录配置读取失败")
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": dirs})
}

func libraryDirectories(store *config.Store) (map[string][]string, error) {
	snapshot, err := store.Snapshot()
	if err != nil {
		return nil, err
	}
	media := objectValue(snapshot["media"])
	dirs := map[string][]string{}
	for _, key := range libraryDirectoryKeys {
		paths := []string{}
		switch value := media[key].(type) {
		case nil:
		case string:
			if value != "" {
				paths = append(paths, value)
			}
		case []any:
			for _, item := range value {
				path, ok := item.(string)
				if !ok {
					return nil, errors.New("目录列表包含无效路径")
				}
				if path != "" {
					paths = append(paths, path)
				}
			}
		default:
			return nil, errors.New("目录配置格式无效")
		}
		dirs[key] = paths
	}
	return dirs, nil
}

func LibraryDirectoryCommand(ctx context.Context, path, action string, in io.Reader, out io.Writer) error {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	store := config.NewStore(path)
	reply := json.NewEncoder(out)
	switch action {
	case "list":
		dirs, err := libraryDirectories(store)
		if err != nil {
			return err
		}
		return reply.Encode(map[string]any{"code": 0, "data": dirs})
	case "update_directory":
		if err := updateLibraryDirectory(store, fields); err != nil {
			return reply.Encode(map[string]any{"code": 1, "msg": err.Error()})
		}
		return reply.Encode(map[string]any{"code": 0})
	case "rename_file":
		database := (config.Application{Path: path}).UserDatabasePath()
		downloaders, err := downloaderconfig.Open(database)
		if err != nil {
			return err
		}
		defer downloaders.Close()
		api := organizationAPI{service: subscriptionService{configStore: store, databasePath: database, downloaders: downloaders}}
		target, err := api.renameMediaFile(ctx, fields)
		if err != nil {
			status, msg := fileOperationError(err)
			return reply.Encode(map[string]any{"code": status, "msg": msg})
		}
		return reply.Encode(map[string]any{"code": 0, "data": map[string]string{"path": target}})
	case "get_sub_path":
		app := config.Application{Path: path}
		api := systemPathAPI{config: store, database: app.UserDatabasePath()}
		raw, _ := fields["dir"].(string)
		filter, _ := fields["filter"].(string)
		if raw == "*DOWNLOAD-FOLDERS*" {
			api.downloaders, err = downloaderconfig.Open(api.database)
			if err != nil {
				return err
			}
			defer api.downloaders.Close()
		}
		items, err := api.entries(ctx, raw, filter)
		if err != nil {
			return reply.Encode(map[string]any{"code": -1, "message": "加载路径失败"})
		}
		return reply.Encode(map[string]any{"code": 0, "count": len(items), "data": items})
	default:
		return errors.New("unknown directory action")
	}
}
