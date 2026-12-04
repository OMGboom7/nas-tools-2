package httpserver

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

type pluginService struct {
	autoSub               *autoSubAPI
	disk                  *diskSpaceAPI
	helper                *downloaderHelperAPI
	iyuu                  *iyuuAPI
	mteamFeed             *mteamFeedService
	doubanSync            *doubanSyncAPI
	archiveMedia          *mediaSyncAPI
	applicationConfigPath string
	archiveContainer      bool
	managedArchive        bool
	legacyURL             string
	client                *http.Client
	system                *systemconfig.Store
	auth                  *nativeAuthentication
	hosts                 *nativeHostsPlugin
	indexers              *nativeIndexerPlugins
	subtitles             *subtitleAPI
	openSubtitles         *openSubtitleAPI
	library               *libraryScraper
	mediaRefresh          *mediaRefreshAPI
	eventWebhook          *eventWebhookAPI
	speedLimiter          *speedLimiterAPI
	mediaSyncDelete       *mediaSyncDeleteAPI
	movieLike             *movieLikeAPI
	siteSignin            *siteSigninAPI
	cloudflare            *cloudflareAPI
	cookieCloud           *cookieCloudAPI
	torrentMark           *torrentMarkAPI
	torrentTransfer       *torrentTransferAPI
	torrentRemover        *torrentRemovalAPI
	autoBackup            *autoBackupAPI
	syncTimer             *organizationAPI
}

type pluginSummary struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Description        string `json:"description"`
	Version            string `json:"version"`
	Author             string `json:"author"`
	AuthorURL          string `json:"authorUrl"`
	Installed          bool   `json:"installed"`
	Running            bool   `json:"running"`
	StoredConfigViewer bool   `json:"storedConfigViewer,omitempty"`
	MarketIcon         string `json:"-"`
	MarketColor        string `json:"-"`
	LegacyConfigEditor bool   `json:"legacyConfigEditor,omitempty"`
	Configurable       bool   `json:"configurable"`
	NativeBindingPage  bool   `json:"nativeBindingPage,omitempty"`
	NativeArchivePage  bool   `json:"nativeArchivePage,omitempty"`
	NativeHistoryPage  bool   `json:"nativeHistoryPage,omitempty"`
	CanViewPage        bool   `json:"canViewPage"`
	HasPage            bool   `json:"hasPage"`
	StateKnown         bool   `json:"stateKnown"`
	Native             bool   `json:"native"`
	ActionsAvailable   bool   `json:"actionsAvailable"`
	scopedLifecycle    bool
}

type pluginsData struct {
	Items             []pluginSummary        `json:"items"`
	ExternalSources   *pluginSourceInventory `json:"externalSources,omitempty"`
	InstalledCount    int                    `json:"installedCount"`
	RunningCount      int                    `json:"runningCount"`
	UnknownStateCount int                    `json:"unknownStateCount"`
}

var pluginIDPattern = systemconfig.PluginIDPattern

func (service pluginService) serveList(response http.ResponseWriter, request *http.Request) {
	if service.system != nil {
		service.serveNativePluginCatalog(response, request)
		return
	}
	token, ok := requireServiceToken(response, request)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 20*time.Second)
	defer cancel()
	data, result, err := service.list(ctx, token)
	if !handlePluginResult(response, result, err, "plugin list is unavailable") {
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"code": 0, "success": true, "data": data})
}

func (service pluginService) install(response http.ResponseWriter, request *http.Request) {
	service.mutate(response, request, true)
}

func (service pluginService) uninstall(response http.ResponseWriter, request *http.Request) {
	service.mutate(response, request, false)
}

func (service pluginService) mutate(response http.ResponseWriter, request *http.Request, install bool) {
	action := "uninstall"
	if install {
		action = "install"
	}
	if service.dispatchPlugin(response, request, strings.TrimSpace(request.PathValue("id")), action) {
		return
	}
	if service.unavailablePluginRoute(response, request) {
		return
	}
	service.mutateUnmanaged(response, request, action)
}

func (service pluginService) mutateUnmanaged(response http.ResponseWriter, request *http.Request, action string) {
	install := action == "install"
	token, ok := requireServiceToken(response, request)
	if !ok {
		return
	}
	id := strings.TrimSpace(request.PathValue("id"))
	if !pluginIDPattern.MatchString(id) {
		writeAPIError(response, http.StatusBadRequest, 400, "invalid plugin id")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 45*time.Second)
	defer cancel()
	current, ok := service.pluginForMutation(ctx, response, request, id, token)
	if !ok {
		return
	}
	if current == nil {
		writeAPIError(response, http.StatusNotFound, 404, "plugin not found")
		return
	}
	if !current.scopedLifecycle && install && current.Installed {
		writeJSON(response, http.StatusOK, map[string]any{"code": 0, "success": true, "message": "plugin is already installed"})
		return
	}
	if !current.scopedLifecycle && !install && !current.Installed {
		writeAPIError(response, http.StatusConflict, 409, "plugin is not installed")
		return
	}
	if service.legacyURL == "" {
		writeAPIError(response, 501, 501, "此插件的安装和卸载仍需要旧后端")
		return
	}
	result, err := postLegacy(ctx, service.client, service.legacyURL, "/api/v1/plugin/"+action, token, url.Values{"id": {id}})
	if !handlePluginResult(response, result, err, "plugin operation failed") {
		return
	}
	message := text(result["msg"])
	if message == "" {
		message = text(result["message"])
	}
	if message == "" {
		message = "plugin operation completed"
	}
	writeJSON(response, http.StatusOK, map[string]any{"code": 0, "success": true, "message": message, "msg": message})
}

// Bundled plugins use the same installation record as the market. External
// extensions can still be discovered by their owner in a proxy deployment.
func (service pluginService) pluginForMutation(ctx context.Context, response http.ResponseWriter, request *http.Request, id, token string) (*pluginSummary, bool) {
	if service.system != nil {
		administrator, ok := service.catalogReader(response, request)
		if !ok {
			return nil, false
		}
		catalog, err := bundledPluginCatalog()
		if err != nil {
			writeAPIError(response, 500, 500, "bundled plugin catalog is invalid")
			return nil, false
		}
		if entry, found := catalog[id]; found {
			if entry.AuthLevel > 1 && !administrator {
				return nil, true
			}
			return service.localPluginForMutation(ctx, response, id)
		}
		external, err := service.externalPluginCatalog(ctx, id)
		if err != nil {
			writeAPIError(response, 503, 503, "插件目录不可用")
			return nil, false
		}
		if entry, known := external[id]; known {
			if !entry.Visible(pluginReaderLevel(administrator)) {
				return nil, true
			}
			return service.localPluginForMutation(ctx, response, id)
		}
		if service.legacyURL == "" {
			return nil, true
		}
	}
	result, err := service.legacyMarket(ctx, token, false)
	if !handlePluginResult(response, result, err, "plugin list is unavailable") {
		return nil, false
	}
	for key, raw := range objectValue(legacyPayload(result)["result"]) {
		entry := objectValue(raw)
		if pluginMarketID(key, entry) != id {
			continue
		}
		if service.system != nil {
			return service.localPluginForMutation(ctx, response, id)
		}
		return &pluginSummary{ID: id, Installed: truthy(entry["installed"]), scopedLifecycle: legacyPayload(result)["scoped_lifecycle"] == true}, true
	}
	return nil, true
}

func (service pluginService) localPluginForMutation(ctx context.Context, response http.ResponseWriter, id string) (*pluginSummary, bool) {
	key := systemconfig.PluginLifecycleKey(id)
	state, err := service.system.ReadMany(ctx, []string{"UserInstalledPlugins", key})
	if err != nil {
		writeAPIError(response, 502, 502, "installed plugin state is unavailable")
		return nil, false
	}
	ids, err := systemconfig.DecodeInstalledPlugins(state["UserInstalledPlugins"])
	if err != nil {
		writeAPIError(response, 502, 502, "installed plugin state is invalid")
		return nil, false
	}
	return &pluginSummary{ID: id, Installed: slices.Contains(ids, id), scopedLifecycle: state[key] != ""}, true
}

func (service pluginService) legacyMarket(ctx context.Context, token string, withRuntime bool) (map[string]any, error) {
	form := url.Values{}
	if withRuntime {
		form.Set("with_runtime", "1")
	}
	return postLegacy(ctx, service.client, service.legacyURL, "/api/v1/plugin/apps", token, form)
}

func pluginMarketID(key string, entry map[string]any) string {
	if id := strings.TrimSpace(text(entry["id"])); id != "" {
		return id
	}
	return strings.TrimSpace(key)
}

func (service pluginService) list(ctx context.Context, token string) (pluginsData, map[string]any, error) {
	appsResult, err := service.legacyMarket(ctx, token, true)
	if err != nil || int(number(appsResult["code"])) != 0 {
		return pluginsData{}, appsResult, err
	}
	payload := legacyPayload(appsResult)
	apps := objectValue(payload["result"])
	withRuntime := payload["runtime_included"] == true
	var running map[string]any
	if !withRuntime {
		// Unupgraded data hosts only expose live state through the original list.
		runningResult, err := service.legacyInstalledPlugins(ctx, token, nil)
		if err != nil || int(number(runningResult["code"])) != 0 {
			return pluginsData{}, runningResult, err
		}
		running = objectValue(legacyPayload(runningResult)["result"])
	}
	data := pluginsData{Items: make([]pluginSummary, 0, len(apps))}
	for key, raw := range apps {
		app := objectValue(raw)
		id := pluginMarketID(key, app)
		if !pluginIDPattern.MatchString(id) {
			continue
		}
		name := cleanPluginText(app["name"], 120)
		if name == "" {
			name = id
		}
		item := pluginSummary{
			ID:          id,
			Name:        name,
			Description: cleanPluginText(app["desc"], 500),
			Version:     cleanPluginText(app["version"], 40),
			Author:      cleanPluginText(app["author"], 100),
			AuthorURL:   safePluginURL(text(app["author_url"])),
			Installed:   truthy(app["installed"]),
			StateKnown:  true, ActionsAvailable: true,
		}
		if withRuntime {
			state := objectValue(app["runtime"])
			item.StateKnown = !item.Installed || len(state) > 0
			if known, ok := state["known"].(bool); ok {
				item.StateKnown = known
			}
			item.Running = item.StateKnown && state["running"] == true
			item.Configurable = state["configurable"] == true
			item.HasPage = state["hasPage"] == true
		} else if rawRunning, found := running[id]; found {
			configuration := objectValue(rawRunning)
			item.Installed = true
			item.Running = truthy(configuration["state"])
			item.Configurable = len(sliceOrJSON(configuration["fields"])) > 0 || len(objectValue(configuration["fields"])) > 0
			item.HasPage = cleanPluginText(configuration["page"], 120) != ""
		}
		item.CanViewPage = item.HasPage && service.pageHandler(id) != nil
		if item.Installed {
			if !item.StateKnown {
				data.UnknownStateCount++
			}
			data.InstalledCount++
		}
		if item.Running {
			data.RunningCount++
		}
		data.Items = append(data.Items, item)
	}
	sort.Slice(data.Items, func(left, right int) bool {
		if data.Items[left].Installed != data.Items[right].Installed {
			return data.Items[left].Installed
		}
		return strings.ToLower(data.Items[left].Name) < strings.ToLower(data.Items[right].Name)
	})
	return data, appsResult, nil
}

func handlePluginResult(response http.ResponseWriter, result map[string]any, err error, fallback string) bool {
	if err != nil {
		writeAPIError(response, http.StatusBadGateway, 502, "legacy service is unavailable")
		return false
	}
	code := int(number(result["code"]))
	if code == 404 {
		writeAPIError(response, 404, 404, "未找到插件")
		return false
	}
	if code == 409 {
		writeAPIError(response, http.StatusConflict, 409, "插件状态或配置已变化，请刷新后重试")
		return false
	}
	if code == 403 {
		writeAPIError(response, http.StatusUnauthorized, 401, "authorization token is invalid or expired")
		return false
	}
	if code != 0 {
		message := text(result["msg"])
		if message == "" {
			message = text(result["message"])
		}
		if message == "" {
			message = fallback
		}
		writeAPIError(response, http.StatusBadGateway, 502, message)
		return false
	}
	return true
}

func cleanPluginText(value any, limit int) string {
	cleaned := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(text(value), "\x00", ""), "\r", " "))
	cleaned = strings.ReplaceAll(cleaned, "\n", " ")
	runes := []rune(cleaned)
	if len(runes) > limit {
		cleaned = string(runes[:limit])
	}
	return cleaned
}

func safePluginURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return ""
	}
	return parsed.String()
}
