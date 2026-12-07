package httpserver

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/0xforee/nas-tools/backend/internal/hardlinks"
)

type directoryTreeEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Directory bool   `json:"directory"`
	Class     string `json:"-"`
	RootType  string `json:"rootType,omitempty"`
	Direction string `json:"direction,omitempty"`
	Peer      string `json:"peer,omitempty"`
	Label     string `json:"label,omitempty"`
	Locating  bool   `json:"locating,omitempty"`
	Exact     bool   `json:"exact,omitempty"`
}

var directoryTreeHTML = template.Must(template.New("tree").Parse(`<ul class="jqueryFileTree" style="display: none;">{{range .}}{{if .Directory}}<li class="directory {{.Class}} collapsed"><a rel="{{.Path}}">{{.Name}}{{if .Exact}}<span class="link-direction" data-direction="{{.Direction}}">{{.Direction}}</span><span class="link-folder" data-bs-toggle="tooltip" title="{{.Peer}}" data-jump="{{.Peer}}">{{.Label}}</span>{{end}}</a></li>{{else}}<li class="file {{.Class}}"><a rel="{{.Path}}">{{.Name}}</a></li>{{end}}{{end}}</ul>`))

// The legacy tree encodes its initial root twice before form submission.
// Expanded entries and the React browser send the literal absolute path.
func directoryTreePath(raw string) (string, error) {
	for i := 0; i < 2 && !filepath.IsAbs(raw) && strings.Contains(raw, "%"); i++ {
		p, err := url.PathUnescape(raw)
		if err != nil {
			return "", err
		}
		raw = p
	}
	if strings.ContainsRune(raw, 0) || len(raw) > 4096 {
		return "", errors.New("目录路径无效")
	}
	return raw, nil
}

func directoryPeerLabel(path string) string {
	if path == "" {
		return "未设置"
	}
	parts := strings.Split(filepath.ToSlash(filepath.Clean(path)), "/")
	if len(parts) <= 3 {
		return filepath.ToSlash(path)
	}
	return strings.Join([]string{parts[0], parts[1], "...", parts[len(parts)-1]}, "/")
}

func (api systemPathAPI) treeEntries(ctx context.Context, dir string, foldersOnly bool) ([]directoryTreeEntry, error) {
	media, err := api.mediaFolders()
	if err != nil {
		return nil, err
	}
	downloads, err := api.downloadFolders(ctx)
	if err != nil {
		return nil, err
	}
	var paths []string
	switch dir {
	case "*MEDIA-FOLDERS*":
		paths = media
	case "*DOWNLOAD-FOLDERS*":
		paths = downloads
	default:
		paths, err = api.decodedPaths(ctx, dir)
	}
	if err != nil {
		return nil, err
	}
	filter := "ALL"
	if foldersOnly {
		filter = "ONLYDIR"
	}
	entries, err := systemPathEntries(ctx, paths, filter)
	if err != nil {
		return nil, err
	}
	pairs, err := hardlinkPairs(ctx, api.database)
	if err != nil {
		return nil, err
	}
	result := make([]directoryTreeEntry, 0, len(entries))
	for _, e := range entries {
		row := directoryTreeEntry{Name: e.Name, Path: e.Path, Directory: e.Type == "dir"}
		if row.Directory {
			path := filepath.FromSlash(e.Path)
			row.Path = strings.TrimRight(row.Path, "/") + "/"
			if filepath.Dir(path) == path {
				row.Name = row.Path
			}
			classes := []string{}
			if _, found := slices.BinarySearch(media, path); found {
				row.RootType = "media"
				classes = append(classes, "media-folder")
			} else if _, found := slices.BinarySearch(downloads, path); found {
				row.RootType = "download"
				classes = append(classes, "download-folder")
			}
			m, exact := hardlinks.DirectoryMarker(pairs, path)
			if m.Direction != "" {
				row.Direction, row.Exact, row.Locating = m.Direction, exact, m.Locating
				if m.Direction == "→" {
					classes = append(classes, "sync-src")
				} else {
					classes = append(classes, "sync-dest")
				}
				if m.Locating {
					classes = append(classes, "auto-locate")
				}
				if exact {
					row.Peer, row.Label = filepath.ToSlash(m.Peer), directoryPeerLabel(m.Peer)
				}
			}
			row.Class = strings.Join(classes, " ")
		} else if strings.IndexFunc(e.Ext, unicode.IsSpace) == -1 {
			row.Class = "ext_" + e.Ext
		}
		result = append(result, row)
	}
	return result, nil
}

func (api systemPathAPI) serveDirectoryTree(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Vary", "Accept")
	if api.auth == nil || api.config == nil {
		writeAPIError(w, 503, 503, "目录服务不可用")
		return
	}
	if _, err := api.auth.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
		writeAPIError(w, 401, 401, "登录已过期")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if err := r.ParseForm(); err != nil {
		writeAPIError(w, 400, 400, "目录请求无效")
		return
	}
	dir, err := directoryTreePath(r.PostForm.Get("dir"))
	if err != nil {
		writeAPIError(w, 400, 400, "目录路径无效")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	flag := r.PostForm.Get("onlyFolders")
	rows, err := api.treeEntries(ctx, dir, flag == "1" || strings.EqualFold(flag, "true"))
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		if err != nil {
			writeAPIError(w, 400, 400, "加载路径失败")
			return
		}
		writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": rows})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		_, _ = w.Write([]byte(`<ul class="jqueryFileTree"><li>加载路径失败</li></ul>`))
		return
	}
	_ = directoryTreeHTML.Execute(w, rows)
}
