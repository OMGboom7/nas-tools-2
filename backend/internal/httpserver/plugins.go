package httpserver

import (
	"net/http"
	"net/url"
	"strings"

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
	Configurable       bool   `json:"configurable"`
	NativeBindingPage  bool   `json:"nativeBindingPage,omitempty"`
	NativeArchivePage  bool   `json:"nativeArchivePage,omitempty"`
	NativeHistoryPage  bool   `json:"nativeHistoryPage,omitempty"`
	CanViewPage        bool   `json:"canViewPage"`
	HasPage            bool   `json:"hasPage"`
	StateKnown         bool   `json:"stateKnown"`
	Native             bool   `json:"native"`
	ActionsAvailable   bool   `json:"actionsAvailable"`
}

type pluginsData struct {
	Items             []pluginSummary        `json:"items"`
	ExternalSources   *pluginSourceInventory `json:"externalSources,omitempty"`
	InstalledCount    int                    `json:"installedCount"`
	RunningCount      int                    `json:"runningCount"`
	UnknownStateCount int                    `json:"unknownStateCount"`
}

var pluginIDPattern = systemconfig.PluginIDPattern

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
	service.unavailablePlugin(response, request, strings.TrimSpace(request.PathValue("id")))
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
