package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/mediaserver"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

const libraryDisplayKey = "LibraryDisplayModule"
const saveLibraryDisplay = "start_mediaDisplayModuleSync"

var dashboardCommands = map[string]bool{"get_library_spacesize": true, "get_library_mediacount": true, "get_library_resume": true, saveLibraryDisplay: true}
var displayNames = [...]string{"我的媒体库", "正在观看", "最新入库"}

type libraryDisplayModule struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Selected bool   `json:"selected"`
}

func displayModules(enabled [3]bool) []libraryDisplayModule {
	modules := make([]libraryDisplayModule, len(displayNames))
	for i, name := range displayNames {
		modules[i] = libraryDisplayModule{i, name, enabled[i]}
	}
	return modules
}

func (s dashboardService) readModules(ctx context.Context) ([]libraryDisplayModule, error) {
	raw, err := s.system.Get(ctx, libraryDisplayKey)
	if err != nil {
		return nil, err
	}
	var modules []libraryDisplayModule
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &modules); err != nil {
			return nil, err
		}
	}
	if len(modules) == 0 {
		return displayModules([3]bool{true, true, true}), nil
	}
	var seen, enabled [3]bool
	for _, m := range modules {
		if m.ID < 0 || m.ID >= len(displayNames) || displayNames[m.ID] != m.Name || seen[m.ID] {
			return nil, errors.New("首页展示设置无效")
		}
		seen[m.ID] = true
		enabled[m.ID] = m.Selected
	}
	return displayModules(enabled), nil
}

func (s dashboardService) saveModules(ctx context.Context, fields map[string]any) (map[string]any, error) {
	var seen, enabled [3]bool
	if fields["selected"] == nil && fields["unselected"] == nil {
		return map[string]any{"code": 1, "msg": "缺少展示模块"}, nil
	}
	for _, key := range []string{"selected", "unselected"} {
		if fields[key] == nil {
			continue
		}
		items, ok := fields[key].([]any)
		if !ok || len(items) > len(displayNames) {
			return map[string]any{"code": 1, "msg": "展示模块列表无效"}, nil
		}
		for _, item := range items {
			obj, ok := item.(map[string]any)
			if raw, isString := item.(string); isString {
				// Classic checkboxes submit the repr of a fixed three-field dictionary.
				raw = strings.NewReplacer("'", "\"", "True", "true", "False", "false").Replace(raw)
				ok = json.Unmarshal([]byte(raw), &obj) == nil
			}
			id, err := strconv.Atoi(text(obj["id"]))
			if !ok || err != nil || id < 0 || id >= len(displayNames) || obj["name"] != displayNames[id] || seen[id] {
				return map[string]any{"code": 1, "msg": "展示模块无效或重复"}, nil
			}
			seen[id] = true
			enabled[id] = key == "selected"
		}
	}
	if seen == [3]bool{} {
		enabled = [3]bool{true, true, true}
	} // Old empty settings restore all three defaults.
	modules := displayModules(enabled)
	raw, err := json.Marshal(modules)
	if err != nil {
		return nil, err
	}
	if err = s.system.Set(ctx, libraryDisplayKey, string(raw)); err != nil {
		return nil, err
	}
	return map[string]any{"code": 0, "modules": modules}, nil
}

func (s dashboardService) classicDashboard(ctx context.Context, op, user string, fields map[string]any) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch op {
	case saveLibraryDisplay:
		return s.saveModules(ctx, fields)
	case "get_library_spacesize":
		v, e := nativeLibrarySpace(s.config)
		if e != nil {
			return nil, e
		}
		v["code"] = 0
		return v, nil
	case "get_library_mediacount":
		stats, e := s.nativeMediaStatistics(ctx)
		if e != nil {
			return map[string]any{"code": -1, "msg": "媒体库服务器连接失败"}, nil
		}
		return classicDashboardCounts(stats), nil
	case "get_library_resume", "latest":
		n := 12
		if op == "latest" {
			n = 20
		}
		if value := text(fields["num"]); value != "" && value != "0" {
			var err error
			n, err = strconv.Atoi(value)
			if err != nil || n < 1 {
				return map[string]any{"code": 1, "msg": "媒体数量应为正整数"}, nil
			}
		}
		snapshot, e := s.config.Snapshot()
		if e != nil {
			return nil, e
		}
		var rows []any
		if op == "latest" {
			rows, e = s.nativeLatest(ctx, snapshot, user, n)
		} else {
			rows, e = s.nativeResume(ctx, snapshot, user, n)
		}
		if e != nil {
			return map[string]any{"code": -1, "msg": "媒体库服务器连接失败", "list": []any{}}, nil
		}
		return map[string]any{"code": 0, "list": rows}, nil
	case "catalog":
		snapshot, e := s.config.Snapshot()
		if e != nil {
			return nil, e
		}
		cards, e := s.dashboardLibraries(ctx, snapshot, user, true)
		return map[string]any{"code": 0, "libraries": cards}, e
	case "display":
		modules, e := s.readModules(ctx)
		return map[string]any{"code": 0, "modules": modules}, e
	}
	return nil, errors.New("未知媒体库操作")
}

func classicDashboardCounts(statistics map[string]string) map[string]any {
	users, _ := strconv.ParseInt(statistics["users"], 10, 64)
	return map[string]any{"code": 0, "Movie": statistics["movies"], "Series": statistics["series"], "Episodes": statistics["episodes"], "Music": statistics["music"], "User": users}
}

func (s dashboardService) commandHandler(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims, err := s.auth.service.VerifyToken(r.Header.Get("Authorization"))
		if err != nil {
			writeAPIError(w, 401, 401, "登录状态无效")
			return
		}
		fields, err := decodeBrushFields(r.Body)
		if err != nil {
			writeAPIError(w, 400, 400, "媒体库请求无效")
			return
		}
		dashboard := s
		// Browser image elements can use a path-scoped cookie. Existing standalone
		// API clients consume the signed native image without a cookie jar.
		if op == "get_library_resume" && r.Header.Get("Sec-Fetch-Site") == "same-origin" {
			dashboard.artworkSession = r.Header.Get("Authorization")
		}
		result, err := dashboard.classicDashboard(r.Context(), op, claims.Username, fields)
		if err != nil {
			writeAPIError(w, 503, 503, "媒体库操作暂不可用")
			return
		}
		if dashboard.artworkSession != "" && s.images != nil {
			s.images.setImageCookie(w, r, dashboard.artworkSession, classicArtworkCookie, classicArtworkPath)
		}
		w.Header().Set("Cache-Control", "private, no-store")
		writeJSON(w, 200, result)
	}
}

func LibraryDashboardCommand(ctx context.Context, path, op string, in io.Reader, out io.Writer) error {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	store := config.NewStore(path)
	s := dashboardService{config: store, client: &http.Client{}, plex: new(dashboardPlexSession)}
	switch op {
	case "get_library_resume", "latest", "catalog", "artwork":
		s.images, err = legacyDashboardImages(store, text(fields["artwork_key"]))
		if err != nil {
			return err
		}
		if op == "artwork" {
			return legacyDashboardArtwork(ctx, s.images, fields, out)
		}
	}
	if op == saveLibraryDisplay || op == "display" || op == "catalog" {
		release, e := backuprestore.HoldStartup(path)
		if e != nil {
			return e
		}
		defer release()
		s.system, e = systemconfig.Open((config.Application{Path: path}).UserDatabasePath())
		if e != nil {
			return e
		}
		defer s.system.Close()
	}
	reply, err := s.classicDashboard(ctx, op, text(fields["username"]), fields)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(reply)
}

func (s dashboardService) dashboardLibraries(ctx context.Context, snapshot map[string]any, user string, includeUnselected bool) ([]mediaserver.DashboardLibrary, error) {
	raw, err := s.system.Get(ctx, "SyncLibrary")
	if err != nil {
		return nil, err
	}
	var selected []string
	if raw != "" {
		if err = json.Unmarshal([]byte(raw), &selected); err != nil {
			return nil, err
		}
	}
	if len(selected) == 0 && !includeUnselected {
		return []mediaserver.DashboardLibrary{}, nil
	}
	client, kind, settings, err := s.mediaClient(ctx, snapshot)
	if err != nil {
		return nil, err
	}
	cards, err := client.DashboardLibraries(ctx, user, text(settings["play_host"]), selected, includeUnselected)
	for i, card := range cards {
		for j, image := range card.Images {
			cards[i].Images[j] = s.images.rewriteProtected(kind, image)
		}
	}
	return cards, err
}
