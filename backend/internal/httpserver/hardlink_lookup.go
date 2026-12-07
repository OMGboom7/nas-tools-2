package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/hardlinks"
)

const (
	fileHardlinks = "get_filehardlinks"
	dirHardlink   = "get_dirhardlink"
	findHardlinks = "find_hardlinks"
)

type hardlinkFields struct {
	Folders   []string `json:"folders"`
	File      string   `json:"filepath"`
	Directory string   `json:"dirpath"`
	Files     []string `json:"files"`
	Search    string   `json:"dir"`
	ByPath    bool     `json:"byPath"`
}

func hardlinkCommand(action string) bool {
	return action == fileHardlinks || action == dirHardlink || action == findHardlinks
}

func hardlinkPairs(ctx context.Context, databasePath string) ([]hardlinks.Pair, error) {
	db, err := (subscriptionService{databasePath: databasePath}).openNativeSubscriptionDatabase(ctx)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var exists bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='CONFIG_SYNC_PATHS')`).Scan(&exists); err != nil || !exists {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT COALESCE(SOURCE,''),COALESCE(DEST,''),COALESCE(LOCATING,0) FROM CONFIG_SYNC_PATHS WHERE UPPER(MODE)='LINK' ORDER BY SOURCE,ID`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pairs := []hardlinks.Pair{}
	for rows.Next() {
		var p hardlinks.Pair
		var locating int64
		if err := rows.Scan(&p.Source, &p.Destination, &locating); err != nil {
			return nil, err
		}
		p.Locating = locating != 0
		pairs = append(pairs, p)
	}
	return pairs, rows.Err()
}

func hardlinkLookup(ctx context.Context, path, action string, in hardlinkFields) (any, error) {
	if action == findHardlinks {
		if len(in.Files) == 0 {
			return []any{}, nil
		}
		lists, err := hardlinks.Find(ctx, in.Files, in.Search, "")
		if err != nil {
			return map[string]any{"code": 1, "msg": "无法读取文件或搜索目录"}, nil
		}
		if lists == nil {
			return []any{}, nil
		}
		data := map[string][]hardlinks.Link{}
		for i, file := range in.Files {
			key := filepath.Base(file)
			if in.ByPath {
				key = file
			}
			data[key] = lists[i]
		}
		return map[string]any{"code": 0, "data": data}, nil
	}
	pairs, err := hardlinkPairs(ctx, (config.Application{Path: path}).UserDatabasePath())
	if err != nil {
		return nil, err
	}
	if action == "folder-markers" {
		markers := map[string]any{}
		for _, folder := range in.Folders {
			m, exact := hardlinks.DirectoryMarker(pairs, folder)
			if m.Direction != "" {
				markers[folder] = map[string]any{"peer": m.Peer, "direction": m.Direction, "locating": m.Locating, "exact": exact}
			}
		}
		return markers, nil
	}
	var data map[string]any
	switch action {
	case dirHardlink:
		dest := any([]string{})
		m, ok := hardlinks.MatchPair(pairs, in.Directory, true)
		if ok {
			dest = m.Peer
		}
		data = map[string]any{"dirpath": in.Directory, "direction": m.Direction, "hardlink": dest, "locating": m.Locating}
	case fileHardlinks:
		m, ok := hardlinks.MatchPair(pairs, in.File, false)
		links := [][3]string{}
		if ok {
			found, e := hardlinks.Find(ctx, []string{in.File}, m.Peer, m.Root)
			if e != nil {
				return map[string]any{"code": -1, "message": "加载路径失败：无法读取文件或搜索目录"}, nil
			}
			for _, l := range found[0] {
				links = append(links, [3]string{hardlinks.Label(l.File), l.File, l.Directory})
			}
		}
		data = map[string]any{"filepath": in.File, "direction": m.Direction, "hardlinks": links}
	default:
		return nil, errors.New("未知硬链接操作")
	}
	return map[string]any{"code": 0, "count": len(data), "data": data}, nil
}

func HardlinkCommand(ctx context.Context, path, action string, in io.Reader, out io.Writer) error {
	var fields hardlinkFields
	decoder := json.NewDecoder(in)
	if err := decoder.Decode(&fields); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("硬链接请求格式无效")
	}
	result, err := hardlinkLookup(ctx, path, action, fields)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
func (s pluginService) hardlinkResponse(w http.ResponseWriter, r *http.Request, action string, fields hardlinkFields, form bool) {
	if _, err := s.auth.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
		writeAPIError(w, 401, 401, "登录状态无效或已过期")
		return
	}
	result, err := hardlinkLookup(r.Context(), s.applicationConfigPath, action, fields)
	if err != nil {
		writeAPIError(w, 502, 502, "无法读取硬链接同步设置")
		return
	}
	if form {
		payload := result.(map[string]any)
		code := payload["code"]
		delete(payload, "code")
		result = map[string]any{"code": code, "success": code == 0, "message": "", "data": payload}
	}
	writeJSON(w, 200, result)
}
func (s pluginService) hardlinkForm(action, key string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		if err := r.ParseForm(); err != nil || !r.PostForm.Has(key) {
			writeAPIError(w, 400, 400, "缺少文件或目录路径")
			return
		}
		s.hardlinkResponse(w, r, action, hardlinkFields{File: r.PostForm.Get("filepath"), Directory: r.PostForm.Get("dirpath")}, true)
	}
}
