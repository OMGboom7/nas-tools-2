package httpserver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/recognitioncache"
)

func (service pluginService) serveNativeLegacyPluginApps(response http.ResponseWriter, request *http.Request) {
	administrator, ok := service.catalogReader(response, request)
	if !ok {
		return
	}
	request.Body = http.MaxBytesReader(response, request.Body, 128<<10)
	if err := request.ParseForm(); err != nil {
		writeAPIError(response, 400, 400, "invalid plugin market request")
		return
	}
	withRuntime := request.PostForm.Get("with_runtime") == "1"
	data, err := service.nativePluginCatalogData(request.Context(), administrator, withRuntime)
	if err != nil {
		writeAPIError(response, 502, 502, "plugin catalog is unavailable")
		return
	}
	metadata, err := bundledPluginCatalog()
	if err != nil {
		writeAPIError(response, 500, 500, "bundled plugin catalog is invalid")
		return
	}
	result := map[string]any{}
	for _, item := range data.Items {
		entry, bundled := metadata[item.ID]
		if !bundled {
			entry.Icon, entry.Color = item.MarketIcon, item.MarketColor
		}
		row := map[string]any{"id": item.ID, "name": item.Name, "desc": item.Description, "version": item.Version, "author": item.Author, "author_url": item.AuthorURL, "installed": item.Installed, "icon": entry.Icon, "color": entry.Color, "native": item.Native}
		if withRuntime && item.Installed {
			row["runtime"] = map[string]any{"running": item.Running, "known": item.StateKnown,
				"configurable": item.Native && item.Configurable, "hasPage": item.CanViewPage}
		}
		result[item.ID] = row
	}
	// The old helper's statistics backend was disabled and returned {}.
	// Preserve that contract without introducing a fictitious external count.
	reply := map[string]any{"code": 0, "result": result, "statistic": map[string]any{}}
	if withRuntime {
		// A paired external extension still supplies its live form and state.
		complete := true
		for _, item := range data.Items {
			if item.Installed && !item.Native && service.legacyURL != "" {
				complete = false
				break
			}
		}
		if complete {
			reply["runtime_included"] = true
		}
	}
	writeJSON(response, 200, reply)
}

func legacyCommandLimit(cmd string) int {
	if cmd == "save_user_script" {
		return webScriptRequestLimit
	}
	if cmd == "update_category_config" {
		return categoryRequestLimit
	}
	if cmd == "download_torrent" {
		return 256 << 10
	}
	if downloaderPagePaths[cmd] != "" {
		return 2 << 20
	}
	if filterPageActions[cmd] != "" || wordPageActions[cmd] != "" {
		return filterPageLimit
	}
	return 256 << 10
}

func (s pluginService) legacyCommandRoutes(commands map[string]http.HandlerFunc, brush *nativeBrushRunner, subs subscriptionService, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next(w, r)
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, categoryRequestLimit))
		var envelope struct {
			Cmd  string          `json:"cmd"`
			Data json.RawMessage `json:"data"`
		}
		if err != nil || json.Unmarshal(raw, &envelope) != nil || len(raw) > legacyCommandLimit(envelope.Cmd) {
			writeAPIError(w, 400, 400, "原操作格式无效")
			return
		}
		if strings.EqualFold(strings.TrimSpace(envelope.Cmd), "restory_backup") {
			writeAPIError(w, 410, 410, "旧文件名恢复入口已迁移，请在服务页上传 ZIP 并按提示离线恢复")
			return
		}
		if s.auth != nil && hardlinkCommand(envelope.Cmd) {
			var fields hardlinkFields
			if len(envelope.Data) > 0 && json.Unmarshal(envelope.Data, &fields) != nil {
				writeAPIError(w, 400, 400, "硬链接请求格式无效")
				return
			}
			s.hardlinkResponse(w, r, envelope.Cmd, fields, false)
			return
		}
		if s.auth != nil && calendarCommand(envelope.Cmd) {
			if _, err := s.auth.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
				writeAPIError(w, 401, 401, "登录状态无效或已过期")
				return
			}
			fields, err := decodeBrushFields(bytes.NewReader(envelope.Data))
			if err != nil {
				writeAPIError(w, 400, 400, "日历请求格式无效")
				return
			}
			subs.calendarResponse(w, r, envelope.Cmd, fields, false)
			return
		}
		if s.auth != nil && (isRemovalManagement(envelope.Cmd) || envelope.Cmd == executeRemoval || envelope.Cmd == previewRemoval) {
			api := configurationAPI{authentication: s.auth, path: s.applicationConfigPath}
			if !api.requireAdministrator(w, r) {
				return
			}
			fields, e := decodeBrushFields(bytes.NewReader(envelope.Data))
			if e != nil {
				writeAPIError(w, 400, 400, "自动删种操作格式无效")
				return
			}
			api.removalResponse(w, r, envelope.Cmd, fields, false, s.client.Transport)
			return
		}
		if s.auth != nil && recognitioncache.IsCacheAction(envelope.Cmd) {
			api := configurationAPI{authentication: s.auth, path: s.applicationConfigPath}
			if !api.requireAdministrator(w, r) {
				return
			}
			var fields recognitioncache.LegacyFields
			if len(envelope.Data) > 0 {
				if err := json.Unmarshal(envelope.Data, &fields); err != nil {
					writeAPIError(w, 400, 400, "缓存请求格式无效")
					return
				}
			}
			api.cacheAction(w, r, envelope.Cmd, fields, false)
			return
		}
		if brush != nil && brushManagementAction(envelope.Cmd) {
			if !(configurationAPI{authentication: brush.auth}).requireAdministrator(w, r) {
				return
			}
			fields, err := decodeBrushFields(bytes.NewReader(envelope.Data))
			if err != nil {
				writeAPIError(w, 400, 400, errBrushTaskInput.Error())
				return
			}
			brush.taskResponse(w, r, envelope.Cmd, fields, false)
			return
		}
		if envelope.Cmd == "run_brushtask" && brush != nil && brush.words != nil {
			brush.manual(w, r, envelope.Data)
			return
		}
		if envelope.Cmd == "get_plugin_page" {
			s.commandPage(w, r, envelope.Data)
			return
		}
		if envelope.Cmd == "run_plugin_method" {
			s.commandPageMethod(w, r, envelope.Data)
			return
		}
		if s.pluginCommand(w, r, envelope.Cmd, envelope.Data) {
			return
		}
		if envelope.Cmd == "set_system_config" {
			var target struct{ Key string }
			if json.Unmarshal(envelope.Data, &target) == nil && target.Key == "DefaultDownloadSetting" {
				envelope.Cmd = "default_download_setting"
			} else if target.Key == "DefaultDownloader" {
				envelope.Cmd = "default_downloader"
			}
		}
		if handler := commands[envelope.Cmd]; handler != nil {
			if envelope.Cmd == "get_plugins_conf" && len(envelope.Data) > 0 {
				var input struct {
					ID *string `json:"id"`
				}
				if json.Unmarshal(envelope.Data, &input) != nil {
					writeAPIError(w, 400, 400, "插件配置查询无效")
					return
				}
				if input.ID != nil {
					r.PostForm = url.Values{"id": {*input.ID}}
					r.Form = r.PostForm
				}
			}
			if envelope.Cmd == "rename" || envelope.Cmd == "rename_udf" || envelope.Cmd == "re_identification" || envelope.Cmd == "delete_files" || envelope.Cmd == "delete_history" || envelope.Cmd == "rename_file" || envelope.Cmd == "save_user_script" || envelope.Cmd == "update_config" || envelope.Cmd == "set_system_config" || envelope.Cmd == "update_directory" || envelope.Cmd == "get_sub_path" || envelope.Cmd == "refresh_process" || envelope.Cmd == "net_test" || envelope.Cmd == "user_manager" || envelope.Cmd == "list_site_resources" || siteFormActions[envelope.Cmd] != nil || envelope.Cmd == "run_directory_sync" || syncPathCommands[envelope.Cmd] != "" || transferRecordCommands[envelope.Cmd] || dashboardCommands[envelope.Cmd] || mediaPageCommands[envelope.Cmd] || envelope.Cmd == "download_torrent" || envelope.Cmd == "get_downloaded" || downloaderPagePaths[envelope.Cmd] != "" || envelope.Cmd == "default_downloader" || isDownloadProfileCommand(envelope.Cmd) || envelope.Cmd == "name_test" || envelope.Cmd == "rule_test" || envelope.Cmd == "run_userrss" || envelope.Cmd == "rss_articles_download" || envelope.Cmd == "refresh_rss" || rssArticleCommands[envelope.Cmd] || rssManagementPaths[envelope.Cmd] != "" || subscriptionPageCommands[envelope.Cmd] || wordPageActions[envelope.Cmd] != "" || notificationPageOperations[envelope.Cmd] != nil || classicCategoryCommand(envelope.Cmd) || filterPageActions[envelope.Cmd] != "" || envelope.Cmd == "download" || envelope.Cmd == "download_link" || envelope.Cmd == "search" || envelope.Cmd == "sch" || envelope.Cmd == "test_connection" || envelope.Cmd == "get_recommend" || envelope.Cmd == "media_info" || envelope.Cmd == "search_media_infos" || envelope.Cmd == "start_mediasync" || envelope.Cmd == "person_medias" || envelope.Cmd == "media_person" || envelope.Cmd == "pt_info" || envelope.Cmd == "pt_start" || envelope.Cmd == "pt_stop" || envelope.Cmd == "pt_remove" || envelope.Cmd == "get_downloading" {
				r.Body = io.NopCloser(bytes.NewReader(envelope.Data))
				r.ContentLength = int64(len(envelope.Data))
			} else {
				r.Body = http.NoBody
				r.ContentLength = 0
			}
			handler(w, r)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		next(w, r)
	}
}

// The old settings page posts JSON commands. Keep the original complete-config
// semantics and use the same local handlers as old form clients.
func (s pluginService) pluginCommand(w http.ResponseWriter, r *http.Request, cmd string, raw json.RawMessage) bool {
	var action string
	switch cmd {
	case "install_plugin":
		action = "install"
	case "uninstall_plugin":
		action = "uninstall"
	case "get_plugin_state":
		action = "status"
	case "update_plugin_config":
		action = "config"
	default:
		return false
	}
	if s.system == nil {
		writeAPIError(w, 503, 503, "插件管理需要挂载应用配置和数据库")
		return true
	}
	var in struct {
		ID, Plugin, Fingerprint string
		Config                  json.RawMessage
	}
	if json.Unmarshal(raw, &in) != nil {
		writeAPIError(w, 400, 400, "插件操作格式无效")
		return true
	}
	id := in.ID
	form := url.Values{}
	if action == "config" {
		id = in.Plugin
		if len(in.Config) == 0 || in.Config[0] != '{' {
			writeAPIError(w, 400, 400, "插件配置应为对象")
			return true
		}
		form.Set("config", string(in.Config))
		form.Set("fingerprint", in.Fingerprint)
	}
	id = strings.TrimSpace(id)
	if !pluginIDPattern.MatchString(id) {
		writeAPIError(w, 400, 400, "插件编号无效")
		return true
	}
	form.Set("id", id)
	req := r.Clone(r.Context())
	req.URL.Path = "/api/v1/plugin/" + action
	req.URL.RawQuery = ""
	req.Form, req.PostForm = form, form
	req.Body = http.NoBody
	req.ContentLength = 0
	if !s.dispatchPlugin(w, req, id, action) && !s.unavailablePlugin(w, req, id) {
		if action == "install" || action == "uninstall" {
			req.SetPathValue("id", id)
			s.mutateUnmanaged(w, req, action)
			return true
		}
		if _, ok := s.catalogReader(w, req); ok {
			writeAPIError(w, 501, 501, "当前部署尚未接管此插件命令")
		}
	}
	return true
}
