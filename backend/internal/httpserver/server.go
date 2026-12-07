package httpserver

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/auth"
	"github.com/0xforee/nas-tools/backend/internal/autobackup"
	"github.com/0xforee/nas-tools/backend/internal/browserruntime"
	"github.com/0xforee/nas-tools/backend/internal/cloudflare"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/cookiecloud"
	"github.com/0xforee/nas-tools/backend/internal/customhosts"
	"github.com/0xforee/nas-tools/backend/internal/database"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/filterconfig"
	"github.com/0xforee/nas-tools/backend/internal/mediaarchive"
	"github.com/0xforee/nas-tools/backend/internal/mediasync"
	"github.com/0xforee/nas-tools/backend/internal/notificationconfig"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/recognitioncache"
	"github.com/0xforee/nas-tools/backend/internal/rssparserconfig"
	"github.com/0xforee/nas-tools/backend/internal/rsstaskconfig"
	"github.com/0xforee/nas-tools/backend/internal/searchcache"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
	"github.com/0xforee/nas-tools/backend/internal/sitelogin"
	"github.com/0xforee/nas-tools/backend/internal/sitesignin"
	"github.com/0xforee/nas-tools/backend/internal/sitestats"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
	"github.com/0xforee/nas-tools/backend/internal/torrentremover"
	"github.com/0xforee/nas-tools/backend/internal/transfercache"
	"github.com/0xforee/nas-tools/backend/internal/wordconfig"
)

const version = "0.1.0"

func New(cfg config.Config) (http.Handler, error) {
	return newHandler(cfg, http.DefaultTransport)
}

func newHandler(cfg config.Config, transport http.RoundTripper) (http.Handler, error) {
	handler, _, err := newRuntimeHandler(nil, cfg, transport)
	return handler, err
}

// NewWithContext starts the workers owned by this deployment. The returned
// wait function joins them after ctx cancellation; handler-only New is useful
// for embedders that do not own background execution.
func NewWithContext(ctx context.Context, cfg config.Config) (http.Handler, func(), error) {
	return NewWithMaintenance(ctx, cfg, nil)
}

// NewWithMaintenance connects administrator requests to the owner of the
// standalone process. Embedded servers can omit this capability.
func NewWithMaintenance(ctx context.Context, cfg config.Config, maintenance func(bool) error) (http.Handler, func(), error) {
	if cfg.ApplicationConfigPath == "" {
		return nil, nil, fmt.Errorf("the server requires a local application configuration on the data host")
	}
	return startRuntime(ctx, cfg, http.DefaultTransport, maintenance)
}

func newRuntimeHandler(workerContext context.Context, cfg config.Config, transport http.RoundTripper) (http.Handler, func(), error) {
	return startRuntime(workerContext, cfg, transport, nil)
}

func startRuntime(workerContext context.Context, cfg config.Config, transport http.RoundTripper, maintenance func(bool) error) (http.Handler, func(), error) {
	var runner *rssRunAPI
	handler, err := buildRuntimeRoutes(cfg, transport, &runner, maintenance)
	if err != nil {
		return nil, nil, err
	}
	if workerContext != nil {
		runner.mediaSync.manualJobs.parent = workerContext
	}
	wait := func() {}
	if workerContext != nil && !cfg.DisableLegacy {
		wait = startBusinessNotificationWorker(workerContext, runner.notifications)
	}
	if workerContext != nil && cfg.DisableLegacy && runner.preview.tasks != nil {
		location, err := rssWorkerLocation()
		if err != nil {
			return nil, nil, fmt.Errorf("invalid native RSS worker timezone")
		}
		waitRSS := startRSSWorker(workerContext, runner, location)
		waitRefresh := startSubscriptionRefreshWorker(workerContext, runner.refresh)
		waitSearch := startSubscriptionSearchWorker(workerContext, runner.search)
		wait = func() { waitRSS(); waitRefresh(); waitSearch() }
	}
	if workerContext != nil && cfg.DisableLegacy && runner.organizer != nil {
		waitExisting := wait
		waitSync := startSyncMonitorWorker(workerContext, runner.organizer)
		waitDownloads := startDownloadMonitorWorker(workerContext, runner.organizer)
		waitNotifications := startBusinessNotificationWorker(workerContext, runner.notifications)
		waitMedia := startMediaSyncWorker(workerContext, runner.mediaSync)
		waitSubtitles := startSubtitleWorker(workerContext, runner.subtitles)
		waitOpenSubtitles := startOpenSubtitleWorker(workerContext, runner.openSubtitles)
		waitScraper := startIntakeScraper(workerContext, runner.scraper)
		waitLibrary := startLibraryScraper(workerContext, runner.library)
		waitMediaRefresh := startMediaRefreshWorker(workerContext, runner.mediaRefresh)
		waitEventWebhook := startEventWebhookWorker(workerContext, runner.eventWebhook)
		waitSpeedLimiter := startSpeedLimiterWorker(workerContext, runner.speedLimiter)
		waitMediaDelete := startMediaSyncDeleteWorker(workerContext, runner.mediaSyncDelete)
		waitFavorites := startMovieLikeWorker(workerContext, runner.movieLike)
		waitFuzzy := startFuzzySubscriptionWorker(workerContext, runner.search.fuzzy)
		waitSiteLogin := startSiteLoginWorker(workerContext, runner.siteLogin)
		waitSiteSignin := startSiteSigninWorker(workerContext, runner.siteSignin)
		var waitChatJobs []func()
		if organization.CopySupported {
			for command, spec := range chatJobs {
				if runner.siteSignin.chatJobAvailable(command) {
					waitChatJobs = append(waitChatJobs, startOneShotWorker(workerContext, spec.title, func(ctx context.Context, _ time.Time) error {
						return spec.tick(ctx, runner.siteSignin)
					}))
				}
			}
		}
		waitCloudflare := startCloudflareWorker(workerContext, runner.cloudflare)
		waitStatistics := startSiteStatisticsWorker(workerContext, runner.siteStatistics)
		waitClassicRemoval := startRemovalTimer(workerContext, cfg.ApplicationConfigPath, transport)
		waitTorrentRemover := startTorrentRemovalWorker(workerContext, runner.torrentRemover)
		waitTorrentMark := startTorrentMarkWorker(workerContext, runner.torrentMark)
		waitTransferSchedule := startTransferScheduler(workerContext, runner.torrentTransfer)
		waitCookieCloud := startCookieCloudWorker(workerContext, runner.cookieCloud)
		waitDoubanSync := startDoubanWorker(workerContext, runner.archivePlugin.doubanSync, "豆瓣同步", runner.archivePlugin.doubanSync.tick)
		waitRandom := startDoubanWorker(workerContext, runner.archivePlugin.doubanSync, "电影随机订阅", runner.archivePlugin.doubanSync.movieRandomTick)
		waitRank := startDoubanWorker(workerContext, runner.archivePlugin.doubanSync, "豆瓣榜单", runner.archivePlugin.doubanSync.rankTick)
		waitAutoSub := func() {}
		if a := runner.archivePlugin.autoSub; a != nil {
			waitAutoSub = startOneShotWorker(workerContext, "自动字幕", a.tick)
		}
		waitHelper := startDownloaderHelper(workerContext, runner.archivePlugin.helper)
		waitIyuuSeeds := startIyuuSeeds(workerContext, runner.archivePlugin.iyuu)
		waitAutoBackup := startAutoBackupWorker(workerContext, runner.autoBackup)
		wait = func() {
			waitExisting()
			waitSync()
			waitDownloads()
			waitNotifications()
			waitMedia()
			waitSubtitles()
			waitOpenSubtitles()
			waitScraper()
			waitLibrary()
			waitMediaRefresh()
			waitEventWebhook()
			waitSpeedLimiter()
			waitMediaDelete()
			waitFavorites()
			waitFuzzy()
			waitSiteLogin()
			waitSiteSignin()
			for _, join := range waitChatJobs {
				join()
			}
			waitCloudflare()
			waitStatistics()
			waitTorrentRemover()
			waitClassicRemoval()
			waitTorrentMark()
			waitTransferSchedule()
			waitCookieCloud()
			waitAutoBackup()
			waitDoubanSync()
			waitRank()
			waitRandom()
			waitAutoSub()
			waitHelper()
			waitIyuuSeeds()
		}
	}
	if workerContext != nil {
		waitOthers := wait
		waitBrush := func() {}
		if cfg.ApplicationConfigPath != "" && (cfg.DisableLegacy || cfg.ManagedBrush) {
			waitBrush = startBrushSchedule(workerContext, cfg.ApplicationConfigPath, !cfg.DisableLegacy)
		}
		waitBrushRSS := runner.brush.start(workerContext)
		waitDisk := startDiskSpace(workerContext, runner.archivePlugin.disk)
		waitArchive := startMediaArchiveWorker(workerContext, runner.archivePlugin)
		waitFeed := startMTeamFeed(workerContext, runner.archivePlugin.mteamFeed)
		waitIndexers := startIndexerPluginWorker(workerContext, runner.indexerPlugins)
		wait = func() {
			waitOthers()
			waitBrushRSS()
			waitBrush()
			waitDisk()
			waitArchive()
			waitFeed()
			waitIndexers()
			runner.mediaSync.manualJobs.mu.Lock()
			runner.mediaSync.manualJobs.mu.Unlock()
		}
	}
	return handler, wait, nil
}

func buildHandler(cfg config.Config, transport http.RoundTripper, runnerOut **rssRunAPI) (http.Handler, error) {
	return buildRuntimeRoutes(cfg, transport, runnerOut, nil)
}

func buildRuntimeRoutes(cfg config.Config, transport http.RoundTripper, runnerOut **rssRunAPI, maintenance func(bool) error) (http.Handler, error) {
	if cfg.MinioConfigFile != "" && (!filepath.IsAbs(cfg.MinioConfigFile) || !cfg.DisableLegacy) || cfg.MinioCAFile != "" && (!filepath.IsAbs(cfg.MinioCAFile) || cfg.MinioConfigFile == "" || !cfg.DisableLegacy) {
		return nil, fmt.Errorf("MinIO requires explicit absolute account/trust paths and exclusive Go-only ownership")
	}
	if cfg.HostsPath != "" && (!filepath.IsAbs(cfg.HostsPath) || !cfg.DisableLegacy) {
		return nil, fmt.Errorf("native hosts restoration requires an absolute path and disabled legacy backend")
	}
	images, err := newMediaImageProxy(transport)
	if err != nil {
		return nil, err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", health)
	mux.HandleFunc("/robots.txt", serveRobots)
	var nativeAuth *nativeAuthentication
	var nativeConfig *config.Store
	var nativeSystemConfig *systemconfig.Store
	var nativeDownloaders *downloaderconfig.Store
	var nativeSites *siteconfig.Store
	var nativeSiteLogins *sitelogin.Store
	var nativeSiteSignins *sitesignin.Store
	var nativeCloudflare *cloudflare.Store
	var nativeStatistics *sitestats.Store
	var nativeCookieCloud *cookiecloud.Store
	var nativeTorrentRemovals *torrentremover.Store
	var nativeAutoBackups *autobackup.Store
	var nativeFilters *filterconfig.Store
	var nativeNotifications *notificationconfig.Store
	var nativeRSSParsers *rssparserconfig.Store
	var nativeRSSTasks *rsstaskconfig.Store
	var nativeWords *wordconfig.Store
	var nativeUserDatabasePath string
	if cfg.ApplicationConfigPath != "" {
		application, err := config.LoadApplication(cfg.ApplicationConfigPath)
		if err != nil {
			return nil, err
		}
		if cfg.DisableLegacy {
			if err := database.PrepareNativeUserDatabase(application.UserDatabasePath()); err != nil {
				return nil, fmt.Errorf("prepare native user database: %w", err)
			}
		} else if _, err := database.EnsureMigrationBackup(application.UserDatabasePath()); err != nil {
			return nil, fmt.Errorf("create pre-Go database backup: %w", err)
		}
		nativeUserDatabasePath = application.UserDatabasePath()
		authService, err := auth.NewService(application)
		if err != nil {
			return nil, fmt.Errorf("create native authentication: %w", err)
		}
		authService.WatchConfiguration(cfg.ApplicationConfigPath)
		authentication := nativeAuthentication{service: authService, images: images}
		nativeAuth = &authentication
		nativeSystemConfig, err = systemconfig.Open(application.UserDatabasePath())
		if err != nil {
			return nil, fmt.Errorf("open native system configuration: %w", err)
		}
		nativeConfig = config.NewStore(cfg.ApplicationConfigPath)
		images.config = nativeConfig
		nativeDownloaders, err = downloaderconfig.Open(application.UserDatabasePath())
		if err != nil {
			return nil, fmt.Errorf("open native downloader configuration: %w", err)
		}
		nativeSites, err = siteconfig.Open(application.UserDatabasePath())
		if err != nil {
			return nil, fmt.Errorf("open native site configuration: %w", err)
		}
		nativeSiteLogins, err = sitelogin.Open(application.UserDatabasePath())
		if err != nil {
			return nil, fmt.Errorf("open native site login receipts: %w", err)
		}
		nativeSiteSignins, err = sitesignin.Open(application.UserDatabasePath())
		if err != nil {
			return nil, fmt.Errorf("open native site sign-in receipts: %w", err)
		}
		nativeCloudflare, err = cloudflare.Open(application.UserDatabasePath())
		if err != nil {
			return nil, fmt.Errorf("open native CF receipts: %w", err)
		}
		nativeStatistics, err = sitestats.Open(application.UserDatabasePath())
		if err != nil {
			return nil, fmt.Errorf("open native site statistics: %w", err)
		}
		nativeAutoBackups, err = autobackup.OpenStore(application.UserDatabasePath())
		if err != nil {
			return nil, fmt.Errorf("open native backup receipts: %w", err)
		}
		nativeTorrentRemovals, err = torrentremover.Open(application.UserDatabasePath())
		if err != nil {
			return nil, fmt.Errorf("open native torrent removal: %w", err)
		}
		nativeCookieCloud, err = cookiecloud.Open(application.UserDatabasePath())
		if err != nil {
			return nil, fmt.Errorf("open native CookieCloud receipts: %w", err)
		}
		nativeFilters, err = filterconfig.OpenWritable(application.UserDatabasePath())
		if err != nil {
			return nil, fmt.Errorf("open native filter configuration: %w", err)
		}
		nativeNotifications, err = notificationconfig.Open(application.UserDatabasePath())
		if err != nil {
			return nil, fmt.Errorf("open native notification configuration: %w", err)
		}
		nativeRSSParsers, err = rssparserconfig.Open(application.UserDatabasePath())
		if err != nil {
			return nil, fmt.Errorf("open native RSS parser configuration: %w", err)
		}
		nativeRSSTasks, err = rsstaskconfig.Open(application.UserDatabasePath())
		if err != nil {
			return nil, fmt.Errorf("open native RSS task configuration: %w", err)
		}
		if cfg.DisableLegacy {
			if err := database.InitializeUserData(nativeUserDatabasePath, cfg.ApplicationConfigPath); err != nil {
				return nil, fmt.Errorf("initialize user data: %w", err)
			}
		}
		taskAPI := rssTaskAPI{tasks: nativeRSSTasks, parsers: nativeRSSParsers, filters: nativeFilters}
		for _, path := range []string{"list", "info", "update", "delete"} {
			mux.HandleFunc("POST /api/v1/rss/parser/"+path, taskAPI.serveHTTP)
		}
		for _, path := range []string{"list", "info", "update", "delete"} {
			mux.HandleFunc("POST /api/v1/rss/"+path, taskAPI.serveHTTP)
		}
		mux.HandleFunc("POST /api/v1/rss/item/history", taskAPI.serveHTTP)
		mux.HandleFunc("POST /api/v1/rss/item/set", taskAPI.serveHTTP)
		configuration := configurationAPI{
			store: nativeConfig, authentication: nativeAuth,
			path: cfg.ApplicationConfigPath, system: nativeSystemConfig,
		}
		downloaderConfiguration := downloaderConfigurationAPI{
			store: nativeDownloaders, system: nativeSystemConfig, sites: nativeSites, authentication: nativeAuth,
			client: &http.Client{Transport: transport},
		}
		filterConfiguration := filterConfigurationAPI{store: nativeFilters, authentication: nativeAuth}
		nativeWords, err = wordconfig.Open(application.UserDatabasePath())
		if err != nil {
			return nil, fmt.Errorf("open native custom words: %w", err)
		}
		wordsAPI := customWordsAPI{store: nativeWords, auth: nativeAuth, config: nativeConfig, transport: transport}
		for _, path := range []string{"list", "item/info", "item/update", "item/delete", "item/status", "group/delete", "group/add", "item/export", "item/analyse", "item/import"} {
			mux.HandleFunc("POST /api/v1/words/"+path, wordsAPI.serveHTTP)
		}
		for _, path := range []string{"list", "group/add", "group/default", "group/delete", "group/restore", "rule/update", "rule/delete", "rule/info", "rule/share", "rule/import"} {
			mux.HandleFunc("POST /api/v1/filterrule/"+path, filterConfiguration.serveHTTP)
		}
		mux.HandleFunc("POST /api/v1/user/login", authentication.login)
		mux.HandleFunc("POST /api/v1/user/info", authentication.userInfo)
		mux.HandleFunc("POST /api/v1/user/list", authentication.userList)
		mux.HandleFunc("POST /api/v1/user/manage", authentication.manageUser)
		mux.HandleFunc("POST /api/v1/user/auth", authentication.authorizeUser)
		mux.HandleFunc("POST /api/v1/system/logout", authentication.logout)
		for _, op := range []string{"list", "rename", "delete", "clear"} {
			mux.HandleFunc("POST /api/v1/recognition-cache/"+op, configuration.recognitionCache)
		}
		mux.HandleFunc("POST /api/v1/media/cache/update", configuration.cacheForm(recognitioncache.ModifyTitle))
		mux.HandleFunc("POST /api/v1/media/cache/delete", configuration.cacheForm(recognitioncache.DeleteEntry))
		mux.HandleFunc("POST /api/v1/media/cache/clear", configuration.cacheForm(recognitioncache.ClearCache))
		mux.HandleFunc("POST /api/v1/torrentremover/task/info", configuration.removalForm(readRemovalTasks, true))
		mux.HandleFunc("POST /api/v1/torrentremover/task/list", configuration.removalForm(readRemovalTasks, false))
		mux.HandleFunc("POST /api/v1/torrentremover/task/update", configuration.removalForm(saveRemovalTask, false))
		mux.HandleFunc("POST /api/v1/torrentremover/task/delete", configuration.removalForm(deleteRemovalTask, true))
		mux.HandleFunc("POST /api/v1/config/info", configuration.info)
		mux.HandleFunc("POST /api/v1/config/update", configuration.update)
		mux.HandleFunc("GET /api/v1/config/basic", configuration.basic)
		mux.HandleFunc("GET /api/v1/config/web-customization", configuration.webCustomization)
		mux.HandleFunc("PUT /api/v1/config/web-customization", configuration.webCustomization)
		mux.HandleFunc("GET /api/v1/config/web-customization/active", configuration.webCustomization)
		mux.HandleFunc("GET /api/v1/config/directory", configuration.listDirectories)
		mux.HandleFunc("POST /api/v1/config/directory", configuration.updateDirectory)
		mux.HandleFunc("POST /api/v1/config/set", configuration.setSystem)
		mux.HandleFunc("GET /api/v1/config/preferences/{key}", configuration.preference)
		mux.HandleFunc("PUT /api/v1/config/preferences/{key}", configuration.preference)
		for cmd, path := range downloaderPagePaths {
			mux.HandleFunc("POST /api/v1/download/client/"+path, downloaderConfiguration.clientHandler(cmd, false))
		}
		for path, command := range map[string]string{"info": "get_download_setting", "list": "get_download_setting", "update": "update_download_setting", "delete": "delete_download_setting", "directory": "get_download_dirs", "default": "default_download_setting"} {
			mux.HandleFunc("POST /api/v1/download/config/"+path, downloaderConfiguration.profileForm(command))
		}
	}
	dashboard := dashboardService{
		plex:   &images.plex,
		system: nativeSystemConfig,
		client: &http.Client{Transport: transport},
		images: images,
		config: nativeConfig,
		auth:   nativeAuth,
	}
	mux.HandleFunc("GET /api/v1/dashboard", dashboard.serveHTTP)
	if nativeConfig != nil {
		mux.HandleFunc("POST /api/v1/library/mediaserver/playhistory", dashboard.serveActivity)
		mux.HandleFunc("GET /api/v1/dashboard/activity", dashboard.serveActivity)
		mux.HandleFunc("POST /api/v1/library/space", dashboard.serveCompatSpace)
		mux.HandleFunc("POST /api/v1/library/mediaserver/statistics", dashboard.serveCompatStatistics)
		mux.HandleFunc("POST /api/v1/library/mediaserver/latest", dashboard.serveCompatLatest)
		mux.HandleFunc("POST /api/v1/library/mediaserver/resume", dashboard.serveCompatResume)
	}
	mux.HandleFunc("GET /api/v1/dashboard/image", images.serveHTTP)
	mux.HandleFunc("GET "+classicArtworkPath, dashboard.serveClassicArtwork)
	mux.HandleFunc("GET "+classicImagePath, dashboard.serveClassicImage)
	paths := systemPathAPI{auth: nativeAuth, config: nativeConfig, downloaders: nativeDownloaders, database: nativeUserDatabasePath}
	mux.HandleFunc("POST /api/v1/system/path", paths.serveHTTP)
	mux.HandleFunc("POST /dirlist", paths.serveDirectoryTree)
	systemTools := systemToolsAPI{config: nativeConfig, transport: transport}
	mux.HandleFunc("POST /api/v1/system/version", systemTools.version)
	mux.HandleFunc("POST /api/v1/service/network/test", systemTools.networkTest)
	ruleTest := ruleTestAPI{filters: nativeFilters, words: nativeWords}
	mux.HandleFunc("POST /api/v1/service/rule/test", serviceDiagnostic(ruleTest.testRule).serveForm)
	mux.HandleFunc("GET /api/v1/service/rule/groups", ruleTest.groups)
	mux.HandleFunc("POST /api/v1/media/category/list", (mediaCategoryAPI{config: nativeConfig, configPath: cfg.ApplicationConfigPath, defaultPath: cfg.DefaultCategoryPath}).list)
	mux.HandleFunc("POST /api/v1/rss/preview", (rssPreviewAPI{tasks: nativeRSSTasks, parsers: nativeRSSParsers, config: nativeConfig, transport: transport}).serveHTTP)
	transferHistory := transferHistoryAPI{database: nativeUserDatabasePath}
	mux.HandleFunc("POST /api/v1/organization/history/list", transferHistory.serveHTTP)
	mux.HandleFunc("POST /api/v1/organization/history/statistics", transferHistory.serveHTTP)
	var nativeSearchResources *searchcache.Store
	if nativeConfig != nil {
		nativeSearchResources = searchcache.New()
	}
	search := searchService{}
	searchRuns := &searchActivity{}
	siteLimits := &siteRequestLimiter{}
	var nativeBrowser browserruntime.Renderer
	if cfg.DisableLegacy && cfg.BrowserBinary != "" {
		nativeBrowser = browserruntime.New(cfg.BrowserBinary)
	}
	if nativeSearchResources != nil {
		searchBrowser := nativeBrowser
		if searchBrowser == nil && cfg.BrowserBinary != "" {
			searchBrowser = browserruntime.New(cfg.BrowserBinary)
		}
		search.native = &nativeExternalResourceSearch{progress: searchRuns, system: nativeSystemConfig, auth: nativeAuth, resources: nativeSearchResources, transport: transport, images: images,
			siteLimits: siteLimits, browser: searchBrowser,
			sites: nativeSites, config: nativeConfig, catalogPath: cfg.SiteCatalogPath,
			recognition: &mediaNameAPI{service: subscriptionService{client: &http.Client{Transport: transport}, configStore: nativeConfig, systemConfig: nativeSystemConfig, words: nativeWords}, categories: mediaCategoryAPI{config: nativeConfig, configPath: cfg.ApplicationConfigPath, defaultPath: cfg.DefaultCategoryPath}},
		}
	}
	readSavedSearch := savedSearchResults(nativeAuth, cfg.ApplicationConfigPath, cfg.DisableLegacy)
	if nativeAuth != nil || cfg.DisableLegacy {
		mux.HandleFunc("POST /api/v1/search/result", readSavedSearch)
	}
	mux.HandleFunc("POST /api/v1/search/resources", search.serveHTTP)
	if search.native != nil && nativeAuth != nil && nativeSites != nil {
		mux.HandleFunc("POST /api/v1/site/resources", search.native.siteResourcePage)
		mux.HandleFunc("POST /api/v1/site/browse", search.native.siteResourcePage)
	}
	var organizationJobs *organization.Store
	downloads := downloadService{
		manualGuards: &organizationJobs,
		pureGo:       cfg.DisableLegacy,
		client:       &http.Client{Transport: transport},
		images:       images,
		downloaders:  nativeDownloaders,
		sites:        nativeSites,
		configStore:  nativeConfig,
		systemConfig: nativeSystemConfig,
		resources:    nativeSearchResources,
		auth:         nativeAuth,
		siteLimits:   siteLimits,
		browser:      nativeBrowser,
	}
	mux.HandleFunc("GET /api/v1/downloads", downloads.serveList)
	mux.HandleFunc("GET /api/v1/downloads/submissions", downloads.serveManualSubmissions)
	mux.HandleFunc("GET /api/v1/downloads/transmission-profiles", downloads.serveTransmissionProfiles)
	mux.HandleFunc("GET /api/v1/downloads/qbittorrent-profiles", downloads.serveQbProfiles)
	mux.HandleFunc("POST /api/v1/downloads/qbittorrent-profiles/{id}/{action}", downloads.serveQbProfileAction)
	mux.HandleFunc("GET /api/v1/downloads/seeding", downloads.serveSeedingEvidence)
	mux.HandleFunc("GET /api/v1/downloads/pt-verification", downloads.servePTVerification)
	mux.HandleFunc("POST /api/v1/downloads/pt-verification/{action}", downloads.servePTVerification)
	mux.HandleFunc("GET /api/v1/downloads/pt-admission", downloads.servePTAdmission)
	mux.HandleFunc("POST /api/v1/downloads/pt-admission/{action}", downloads.servePTAdmission)
	mux.HandleFunc("POST /api/v1/downloads/seeding/{action}", downloads.serveSeedingPolicy)
	mux.HandleFunc("POST /api/v1/downloads/transmission-profiles/{id}/{action}", downloads.serveTransmissionProfileAction)
	mux.HandleFunc("POST /api/v1/downloads/submissions/{id}/reconcile", downloads.serveManualReconcile)
	mux.HandleFunc("POST /api/v1/downloads/resource", downloads.addResource)
	mux.HandleFunc("POST /api/v1/downloads/magnet", downloads.addMagnet)
	mux.HandleFunc("POST /api/v1/downloads/torrent", downloads.addTorrent)
	mux.HandleFunc("POST /api/v1/downloads/link", downloads.addSiteLink)
	mux.HandleFunc("POST /api/v1/rss/item/download", (rssItemDownloadAPI{tasks: nativeRSSTasks, downloaders: nativeDownloaders, system: nativeSystemConfig, sites: nativeSites, config: nativeConfig, service: downloads}).serveHTTP)
	mux.HandleFunc("POST /api/v1/downloads/{id}/{action}", downloads.control)
	mux.HandleFunc("POST /api/v1/download/info", downloads.serveProgress)
	mux.HandleFunc("POST /api/v1/download/now", downloads.serveCompatNow)
	mux.HandleFunc("POST /api/v1/download/history", downloads.serveCompatHistory)
	mux.HandleFunc("POST /api/v1/download/start", func(response http.ResponseWriter, request *http.Request) {
		downloads.serveCompatControl(response, request, "start")
	})
	mux.HandleFunc("POST /api/v1/download/stop", func(response http.ResponseWriter, request *http.Request) {
		downloads.serveCompatControl(response, request, "stop")
	})
	mux.HandleFunc("POST /api/v1/download/remove", func(response http.ResponseWriter, request *http.Request) {
		downloads.serveCompatControl(response, request, "remove")
	})
	subscriptions := subscriptionService{
		client:       &http.Client{Transport: transport},
		images:       images,
		downloaders:  nativeDownloaders,
		sites:        nativeSites,
		filters:      nativeFilters,
		configStore:  nativeConfig,
		catalogPath:  cfg.SiteCatalogPath,
		systemConfig: nativeSystemConfig,
		databasePath: nativeUserDatabasePath,
		words:        nativeWords,
	}
	mux.HandleFunc("GET /api/v1/subscriptions", subscriptions.serveList)
	if cfg.DisableLegacy && nativeUserDatabasePath != "" {
		organizationJobs, err = organization.OpenStore(nativeUserDatabasePath)
		if err != nil {
			return nil, fmt.Errorf("open native organization journal: %w", err)
		}
	}
	organizationRecords := organizationJobs
	var mediaSnapshots *mediasync.Store
	if nativeUserDatabasePath != "" {
		mediaSnapshots, err = mediasync.Open(filepath.Join(filepath.Dir(nativeUserDatabasePath), "media.db"))
		if err != nil {
			return nil, fmt.Errorf("open native media snapshots: %w", err)
		}
	}
	var syncLocks *organization.JobLocks
	if organizationRecords != nil {
		syncLocks = &organizationRecords.JobLocks
	} else if nativeUserDatabasePath != "" {
		syncLocks, err = organization.OpenJobLocks(nativeUserDatabasePath)
		if err != nil {
			return nil, fmt.Errorf("open media synchronization lock: %w", err)
		}
	}
	mediaSync := mediaSyncAPI{
		auth: nativeAuth, config: nativeConfig, system: nativeSystemConfig,
		store: mediaSnapshots, guards: organizationRecords, syncLocks: syncLocks,
		transport: transport, pureGo: cfg.DisableLegacy, workerRunning: &atomic.Bool{},
		manualJobs: &manualSyncJobs{parent: context.Background()},
	}
	mux.HandleFunc("GET /api/v1/library/sync", mediaSync.status)
	mux.HandleFunc("GET /api/v1/library/sync/libraries", mediaSync.catalog)
	mux.HandleFunc("POST /api/v1/library/sync", mediaSync.synchronize)
	mux.HandleFunc("POST /api/v1/library/sync/lookup", mediaSync.lookup)
	mux.HandleFunc("POST /api/v1/library/sync/status", mediaSync.compatSyncStatus)
	mux.HandleFunc("GET /api/v1/library/sync/progress", mediaSync.progress)
	mux.HandleFunc("GET /api/v1/library/sync/schedule", mediaSync.scheduleStatus)
	mux.HandleFunc("POST /api/v1/library/sync/schedule/review", mediaSync.scheduleReview)
	mux.HandleFunc("POST /api/v1/library/sync/schedule/activate", mediaSync.scheduleActivate)
	mux.HandleFunc("POST /api/v1/library/sync/schedule/stop", mediaSync.scheduleStop)
	if !organization.CopySupported {
		organizationJobs = nil
	}
	organizer := newDirectoryOrganizer(cfg, subscriptions, organizationJobs)
	organizer.auth, organizer.records = nativeAuth, organizationRecords
	organizer.progress = &transferActivity{}
	if organizer.jobs != nil {
		mediaSync.manualJobs.organizer = &organizer
	} else if !cfg.DisableLegacy && organization.CopySupported && nativeUserDatabasePath != "" {
		manual := organizer
		manual.jobs, err = organization.OpenStore(nativeUserDatabasePath)
		if err != nil {
			return nil, fmt.Errorf("open manual directory journal: %w", err)
		}
		manual.records = manual.jobs
		mediaSync.manualJobs.organizer = &manual
	}

	mux.HandleFunc("GET /api/v1/organization/roots", organizer.serveRoots)
	mux.HandleFunc("POST /api/v1/organization/downloads/completion/review", organizer.serveDownloadCompletionReview)
	mux.HandleFunc("GET /api/v1/organization/downloads/monitor", organizer.serveDownloadMonitorStatus)
	mux.HandleFunc("POST /api/v1/organization/downloads/monitor/review", organizer.serveDownloadMonitorReview)
	mux.HandleFunc("POST /api/v1/organization/downloads/monitor/activate", organizer.serveDownloadMonitorActivate)
	mux.HandleFunc("POST /api/v1/organization/downloads/monitor/stop", organizer.serveDownloadMonitorStop)
	mux.HandleFunc("POST /api/v1/organization/downloads/monitor/dismiss", organizer.serveDownloadMonitorDismiss)
	mux.HandleFunc("POST /api/v1/organization/downloads/plan", organizer.serveDownloadPlan)
	mux.HandleFunc("POST /api/v1/organization/downloads/batches", organizer.serveDownloadBatchSave)
	mux.HandleFunc("GET /api/v1/organization/downloads/batches", organizer.serveDownloadBatchFind)
	mux.HandleFunc("GET /api/v1/organization/downloads/batches/{id}", organizer.serveDownloadBatchGet)
	mux.HandleFunc("POST /api/v1/organization/downloads/batches/{id}/{action}", organizer.serveDownloadBatchAction)
	mux.HandleFunc("GET /api/v1/organization/sync", organizer.serveSyncRecords)
	mux.HandleFunc("GET /api/v1/organization/sync/monitor", organizer.serveMonitorStatus)
	mux.HandleFunc("POST /api/v1/organization/sync/monitor/review", organizer.serveMonitorReview)
	mux.HandleFunc("POST /api/v1/organization/sync/monitor/activate", organizer.serveMonitorActivate)
	mux.HandleFunc("POST /api/v1/organization/sync/monitor/stop", organizer.serveMonitorStop)
	mux.HandleFunc("POST /api/v1/organization/sync/monitor/dismiss", organizer.serveMonitorDismiss)
	mux.HandleFunc("POST /api/v1/organization/sync/config/review", organizer.serveSyncConfigReview)
	mux.HandleFunc("POST /api/v1/organization/sync/config/apply", organizer.serveSyncConfigApply)
	mux.HandleFunc("GET /api/v1/organization/sync/config/receipts", organizer.serveSyncConfigReceipts)
	mux.HandleFunc("POST /api/v1/sync/directory/list", organizer.serveSyncCompatList)
	mux.HandleFunc("POST /api/v1/sync/directory/info", organizer.serveSyncCompatInfo)
	mux.HandleFunc("POST /api/v1/sync/directory/update", organizer.serveSyncCompatUpdate)
	mux.HandleFunc("POST /api/v1/sync/directory/status", organizer.serveSyncCompatStatus)
	mux.HandleFunc("POST /api/v1/sync/directory/delete", organizer.serveSyncCompatDelete)
	mux.HandleFunc("POST /api/v1/organization/sync/plan", organizer.serveDirectSyncPlan)
	mux.HandleFunc("POST /api/v1/organization/sync/jobs", organizer.serveDirectSyncCreate)
	mux.HandleFunc("GET /api/v1/organization/unknown", organizer.serveUnknown)
	mux.HandleFunc("POST /api/v1/organization/unknown/list", organizer.serveCompatUnknownList)
	mux.HandleFunc("POST /api/v1/organization/unknown/delete", organizer.serveCompatUnknownDelete)
	mux.HandleFunc("GET /api/v1/organization/unknown/redo/chat/{job}", organizer.chatRedoRecords)
	mux.HandleFunc("POST /api/v1/organization/unknown/redo", organizer.serveLegacyRedo)
	mux.HandleFunc("POST /api/v1/organization/unknown/redo/plan", organizer.serveLegacyRedoPreview)
	mux.HandleFunc("GET /api/v1/organization/legacy/batches/{id}", organizer.serveLegacyBatch)
	mux.HandleFunc("POST /api/v1/organization/legacy/batches/{id}/{action}", organizer.serveLegacyBatchAction)
	mux.HandleFunc("POST /api/v1/organization/unknown/renameudf", organizer.serveLegacyCustomRename)
	mux.HandleFunc("POST /api/v1/organization/unknown/renameudf/plan", organizer.serveLegacyCustomPreview)
	mux.HandleFunc("POST /api/v1/organization/unknown/rename", organizer.serveLegacyRename)
	mux.HandleFunc("POST /api/v1/organization/unknown/rename/plan", organizer.serveLegacyRenamePreview)
	mux.HandleFunc("GET /api/v1/organization/unknown/{id}/delete-review", organizer.serveUnknownDeleteReview)
	mux.HandleFunc("POST /api/v1/organization/unknown/{id}/delete", organizer.serveUnknownDelete)
	mux.HandleFunc("GET /api/v1/organization/unknown/deletions", organizer.serveUnknownDeletes)
	mux.HandleFunc("POST /api/v1/organization/unknown/deletions/{receipt}/restore", organizer.serveUnknownRestore)
	mux.HandleFunc("GET /api/v1/organization/history", organizer.serveHistoryRecords)
	mux.HandleFunc("POST /api/v1/organization/history/delete/selection", organizer.mediaRemovalCommand(true, "select"))
	mux.HandleFunc("POST /api/v1/organization/files/delete/selection", organizer.mediaRemovalCommand(false, "select"))
	mux.HandleFunc("POST /api/v1/organization/history/delete", organizer.serveCompatHistoryRemoval)
	mux.HandleFunc("POST /api/v1/organization/history/delete/plan", organizer.serveCompatHistoryRemovalPreview)
	mux.HandleFunc("GET /api/v1/organization/files", organizer.serveFileBrowser)
	mux.HandleFunc("POST /api/v1/organization/files/rename", organizer.serveFileRename)
	mux.HandleFunc("POST /api/v1/organization/files/delete/plan", organizer.serveCompatMediaFilesPreview)
	mux.HandleFunc("POST /api/v1/organization/files/delete", organizer.serveCompatMediaFilesRemoval)
	mux.HandleFunc("GET /api/v1/organization/media-removals", organizer.serveMediaRemovalStatus)
	mux.HandleFunc("POST /api/v1/organization/media-removals/browse", organizer.serveMediaRemovalBrowse)
	mux.HandleFunc("POST /api/v1/organization/media-removals/preview", organizer.serveMediaRemovalPreview)
	mux.HandleFunc("POST /api/v1/organization/media-removals", organizer.serveMediaRemovalCreate)
	mux.HandleFunc("GET /api/v1/organization/media-removals/{id}", organizer.serveMediaRemovalRecord)
	mux.HandleFunc("POST /api/v1/organization/media-removals/{id}/{action}", organizer.serveMediaRemovalRecord)
	mux.HandleFunc("GET /api/v1/organization/reservation-releases", organizer.serveReservationReleaseStatus)
	mux.HandleFunc("POST /api/v1/organization/reservation-releases/preview", organizer.serveReservationReleasePreview)
	mux.HandleFunc("POST /api/v1/organization/reservation-releases", organizer.serveReservationRelease)
	mux.HandleFunc("GET /api/v1/organization/reservation-releases/{id}", organizer.serveReservationReleaseRecord)
	// Unsupported native actions must not fall through to a generic Flask proxy.
	reservationReleaseFallback := func(w http.ResponseWriter, r *http.Request) {
		if !organizer.jobsAuthorized(w, r) {
			return
		}
		writeAPIError(w, http.StatusMethodNotAllowed, 405, "unsupported native reservation-release method or action")
	}
	mux.HandleFunc("/api/v1/organization/reservation-releases", reservationReleaseFallback)
	mux.HandleFunc("/api/v1/organization/reservation-releases/", reservationReleaseFallback)
	mux.HandleFunc("POST /api/v1/organization/plan", organizer.servePlan)
	mux.HandleFunc("GET /api/v1/organization/jobs", organizer.serveJobs)
	mux.HandleFunc("POST /api/v1/organization/jobs", organizer.serveCreateJob)
	mux.HandleFunc("GET /api/v1/organization/jobs/{id}", organizer.serveJob)
	mux.HandleFunc("GET /api/v1/organization/jobs/{id}/unknown-status", organizer.serveUnknownReview)
	mux.HandleFunc("GET /api/v1/organization/jobs/{id}/source-restore", organizer.serveSourceRestoreReview)
	mux.HandleFunc("POST /api/v1/organization/jobs/{id}/{action}", organizer.serveJobAction)
	rssRunner := &rssRunAPI{mediaSync: &mediaSync, organizer: &organizer, pureGo: cfg.DisableLegacy, filters: nativeFilters,
		preview:     rssPreviewAPI{tasks: nativeRSSTasks, parsers: nativeRSSParsers, config: nativeConfig, transport: transport},
		download:    rssItemDownloadAPI{tasks: nativeRSSTasks, downloaders: nativeDownloaders, system: nativeSystemConfig, sites: nativeSites, config: nativeConfig, service: downloads},
		recognition: mediaNameAPI{service: subscriptions, categories: mediaCategoryAPI{config: nativeConfig, configPath: cfg.ApplicationConfigPath, defaultPath: cfg.DefaultCategoryPath}},
	}
	var brushAdmin *nativeBrushRunner
	if nativeAuth != nil && nativeWords != nil && nativeSystemConfig != nil {
		brushAdmin = &nativeBrushRunner{path: cfg.ApplicationConfigPath, auth: nativeAuth, catalog: cfg.SiteCatalogPath}
		if cfg.DisableLegacy {
			brushAdmin.generation, brushAdmin.words, brushAdmin.settings = rand.Text(), nativeWords, nativeSystemConfig
			rssRunner.brush = brushAdmin
		}
		for endpoint, action := range brushForms {
			if action != "run_brushtask" || cfg.DisableLegacy {
				mux.HandleFunc("POST /api/v1/brushtask/"+endpoint, brushAdmin.taskForm(action))
			}
		}
		mux.HandleFunc("GET /api/v1/brush-tasks", brushAdmin.schedules)
		mux.HandleFunc("POST /api/v1/brush-tasks", brushAdmin.schedules)
		mux.HandleFunc("GET /api/v1/brush-tasks/options", brushAdmin.schedules)
		mux.HandleFunc("GET /api/v1/brush-tasks/{id}/history", brushAdmin.schedules)
		mux.HandleFunc("PATCH /api/v1/brush-tasks/{id}/schedule", brushAdmin.schedules)
	}
	mux.HandleFunc("POST /api/v1/rss/run", rssRunner.serveHTTP)
	mux.HandleFunc("POST /api/v1/subscriptions/search/plan", (subscriptionSearchPlanner{runner: rssRunner, search: search.native}).serveHTTP)
	subscriptionRunner := &subscriptionSearchRunner{planner: subscriptionSearchPlanner{runner: rssRunner, search: search.native}}
	rssRunner.search = subscriptionRunner
	subscriptionRunner.feeds = &subscriptionRSSAPI{runner: subscriptionRunner}
	subscriptionRunner.fuzzy = &fuzzySubscriptionAPI{runner: subscriptionRunner, records: organizationRecords}
	fuzzy := subscriptionRunner.fuzzy
	mux.HandleFunc("GET /api/v1/fuzzy-subscriptions", fuzzy.statusHTTP)
	mux.HandleFunc("GET /api/v1/fuzzy-subscriptions/{type}/{id}", fuzzy.sourceHTTP)
	mux.HandleFunc("POST /api/v1/fuzzy-subscriptions/{type}/{id}/{action}", fuzzy.sourceHTTP)
	mux.HandleFunc("GET /api/v1/fuzzy-subscriptions/jobs/{batch}", fuzzy.batchHTTP)
	mux.HandleFunc("POST /api/v1/fuzzy-subscriptions/jobs/{batch}/{action}", fuzzy.batchHTTP)
	mux.HandleFunc("/api/v1/fuzzy-subscriptions", fuzzy.fallback)
	mux.HandleFunc("/api/v1/fuzzy-subscriptions/", fuzzy.fallback)
	mux.HandleFunc("POST /api/v1/subscriptions/rss/run", subscriptionRunner.feeds.serveHTTP)
	mux.HandleFunc("POST /api/v1/subscriptions/search/run", subscriptionRunner.serveHTTP)
	mux.HandleFunc("POST /api/v1/subscriptions/{type}/{id}/reconcile", subscriptionRunner.serveReconcile)
	mux.HandleFunc("/api/v1/subscriptions/", subscriptionRunner.editionFallback)
	for _, kind := range []string{"MOV", "TV"} {
		handler := func(w http.ResponseWriter, r *http.Request) {
			r.SetPathValue("type", kind)
			subscriptionRunner.serveEditionStatus(w, r)
		}
		mux.HandleFunc("GET /api/v1/subscriptions/"+kind+"/{id}/upgrade", handler)
		mux.HandleFunc("POST /api/v1/subscriptions/"+kind+"/{id}/upgrade/reset", handler)
		mux.HandleFunc("POST /api/v1/subscriptions/"+kind+"/{id}/upgrade", subscriptionRunner.editionFallback)
	}
	mux.HandleFunc("GET /api/v1/subscription-editions", subscriptionRunner.serveEditionReceipts)
	mux.HandleFunc("GET /api/v1/subscription-editions/{cycle}", subscriptionRunner.serveEditionReceipts)
	mux.HandleFunc("/api/v1/subscription-editions", subscriptionRunner.editionFallback)
	mux.HandleFunc("/api/v1/subscription-editions/", subscriptionRunner.editionFallback)
	mux.HandleFunc("GET /api/v1/subscription-file-selections", subscriptionRunner.serveSubscriptionFiles)
	mux.HandleFunc("GET /api/v1/subscription-file-selections/{selection}", subscriptionRunner.serveSubscriptionFiles)
	mux.HandleFunc("POST /api/v1/subscription-file-selections/{selection}/{action}", subscriptionRunner.serveSubscriptionFiles)
	mux.HandleFunc("/api/v1/subscription-file-selections", subscriptionRunner.editionFallback)
	mux.HandleFunc("/api/v1/subscription-file-selections/", subscriptionRunner.editionFallback)
	rssRunner.refresh = &subscriptionRefreshAPI{service: subscriptions, auth: nativeAuth, pureGo: cfg.DisableLegacy}
	mux.HandleFunc("POST /api/v1/subscriptions/refresh", rssRunner.refresh.serveHTTP)
	rssNames := rssNameAPI{tasks: nativeRSSTasks, filters: nativeFilters, recognition: rssRunner.recognition}
	mux.HandleFunc("POST /api/v1/rss/name/test", rssNames.serveHTTP)
	nameTest := rssRunner.recognition
	mux.HandleFunc("POST /api/v1/service/name/test", nameTest.serveHTTP)
	mux.HandleFunc("GET /api/v1/service/mediainfo", nameTest.serveAPIKey)
	mux.HandleFunc("/api/v1/service/mediainfo", func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Allow", "GET, HEAD")
		writeAPIError(response, http.StatusMethodNotAllowed, 405, "method not allowed")
	})
	mux.HandleFunc("POST /subscribe", subscriptions.serveSeerrApproval)
	if nativeAuth != nil {
		mux.HandleFunc("POST /api/v1/subscribe/movie/date", subscriptions.calendarForm(movieDates))
		mux.HandleFunc("POST /api/v1/subscribe/tv/date", subscriptions.calendarForm(tvDates))
		mux.HandleFunc("POST /api/v1/subscribe/info", subscriptions.calendarForm(subDetail))
		mux.HandleFunc("GET /ical", subscriptions.serveCalendarFile)
	}
	mux.HandleFunc("POST /api/v1/subscribe/movie/list", subscriptions.withNativeStorage(subscriptions.serveCompatMovieList))
	mux.HandleFunc("POST /api/v1/subscribe/tv/list", subscriptions.withNativeStorage(subscriptions.serveCompatTVList))
	mux.HandleFunc("POST /api/v1/subscribe/history", subscriptions.withNativeStorage(subscriptions.serveCompatHistoryList))
	mux.HandleFunc("POST /api/v1/subscribe/redo", subscriptions.withNativeStorage(subscriptions.serveCompatSubscriptionHistoryRedo))
	mux.HandleFunc("POST /api/v1/subscribe/add", subscriptions.withNativeStorage(subscriptions.serveCompatSubscriptionUpsert))
	mux.HandleFunc("POST /api/v1/subscribe/delete", subscriptions.withNativeStorage(subscriptions.serveCompatSubscriptionRemove))
	mux.HandleFunc("POST /api/v1/subscribe/cache/delete", func(w http.ResponseWriter, r *http.Request) {
		if nativeAuth == nil || nativeRSSTasks == nil {
			writeAPIError(w, 503, 503, "subscription cache unavailable")
			return
		}
		if err := nativeRSSTasks.ClearSubscriptionCache(r.Context()); err != nil {
			writeAPIError(w, 502, 502, "subscription cache reset failed")
			return
		}
		writeJSON(w, 200, map[string]any{"code": 0})
	})
	mux.HandleFunc("POST /api/v1/subscribe/history/delete", subscriptions.withNativeStorage(subscriptions.serveCompatHistoryRemove))
	mux.HandleFunc("POST /api/v1/subscribe/search", subscriptionRunner.serveCompatSearch)
	mux.HandleFunc("POST /api/v1/subscriptions", subscriptions.upsert)
	mux.HandleFunc("POST /api/v1/media/tv/seasons", subscriptions.serveCompatTVSeasons)
	mux.HandleFunc("GET /api/v1/subscriptions/options", subscriptions.serveOptions)
	mux.HandleFunc("POST /api/v1/site/indexers", subscriptions.serveCompatIndexers)
	mux.HandleFunc("POST /api/v1/subscriptions/{type}/{id}/{action}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("action") == "refresh" {
			subscriptionRunner.serveHTTP(w, r)
			return
		}
		subscriptions.control(w, r)
	})
	mux.HandleFunc("POST /api/v1/subscriptions/history/{type}/{id}/{action}", subscriptions.controlHistory)
	discovery := discoveryService{client: &http.Client{Transport: transport}, images: images, config: nativeConfig, databasePath: nativeUserDatabasePath, mediaCache: &mediaSync}
	mediaDetails := mediaDetailAPI{service: subscriptions, cache: &mediaSync, discovery: discovery, auth: nativeAuth}
	titleCatalog := mediaTitleCatalog{mediaDetailAPI: mediaDetails, categories: organizer.recognition.categories}
	if nativeWords != nil {
		mux.HandleFunc("POST /api/v1/media/info", titleCatalog.serveClassicInfo)
		mux.HandleFunc("POST /api/v1/recommend/list", titleCatalog.serveRecommendationList)
		mux.HandleFunc("POST /api/v1/media/search", titleCatalog.serve)
		mux.HandleFunc("GET /api/v1/media/search", titleCatalog.serve)
	}
	mux.HandleFunc("GET /media_detail", mediaDetailRedirect)
	mux.HandleFunc("POST /media_detail", mediaDetailRedirect)
	mux.HandleFunc("GET /api/v1/media/details/{kind}/{id}", mediaDetails.serveDetail)
	mux.HandleFunc("GET /api/v1/media/details/tv/{id}/seasons/{season}", mediaDetails.serveSeason)
	mux.HandleFunc("GET /api/v1/media/details/{kind}/{id}/related/{relation}", mediaDetails.serveRelated)
	mux.HandleFunc("GET /api/v1/media/details/{kind}/{id}/playback", mediaDetails.servePlayback)
	mux.HandleFunc("GET /api/v1/media/people", mediaDetails.servePeople)
	mux.HandleFunc("GET /api/v1/media/people/{id}/credits", mediaDetails.servePersonCredits)
	mux.HandleFunc("POST /api/v1/media/person", mediaDetails.servePersonCredits)
	mux.HandleFunc("POST /api/v1/media/detail", mediaDetails.serveDetail)
	mux.HandleFunc("POST /api/v1/media/similar", mediaDetails.serveRelated)
	mux.HandleFunc("POST /api/v1/media/recommendations", mediaDetails.serveRelated)
	mux.HandleFunc("POST /api/v1/discovery", discovery.serveHTTP)
	sites := siteService{client: &http.Client{Transport: transport}, downloaders: nativeDownloaders, store: nativeSites, filters: nativeFilters, configStore: nativeConfig, catalogPath: cfg.SiteCatalogPath, siteLimits: siteLimits, browser: nativeBrowser}
	if sites.browser == nil && cfg.BrowserBinary != "" {
		sites.browser = browserruntime.New(cfg.BrowserBinary)
	}

	if nativeConfig != nil {
		runDirectorySync := sites.manualDirectorySync(cfg.ApplicationConfigPath, mediaSync.manualJobs)
		mux.HandleFunc("GET /api/v1/sync/directory/run", runDirectorySync)
		mux.HandleFunc("GET /api/v1/sync/run", runDirectorySync)
	}

	nativeSiteLogin := &siteLoginAPI{store: nativeSiteLogins, sites: nativeSites, config: nativeConfig, auth: nativeAuth, browser: nativeBrowser, transport: transport, catalogPath: cfg.SiteCatalogPath, limits: siteLimits, guards: &organizationJobs, pureGo: cfg.DisableLegacy}
	rssRunner.siteLogin = nativeSiteLogin
	nativeSiteSignin := &siteSigninAPI{configPath: cfg.ApplicationConfigPath, subscriptions: subscriptionRunner, store: nativeSiteSignins, login: nativeSiteLogin, system: nativeSystemConfig, channels: nativeNotifications, cache: &sitesignin.FileCache{Directory: filepath.Dir(cfg.ApplicationConfigPath)}}
	if cfg.DisableLegacy && organizationJobs != nil {
		nativeSiteSignin.organizer = &organizer
		nativeSiteSignin.maintenance = maintenance
		nativeSiteSignin.removal = &chatRemovalService{cfg.ApplicationConfigPath, subscriptions, downloads}
	}
	rssRunner.siteSignin = nativeSiteSignin
	nativeStats := &siteStatisticsAPI{store: nativeStatistics, login: nativeSiteLogin, signin: nativeSiteSignin}
	nativeSiteSignin.statistics = nativeStats
	rssRunner.siteStatistics = nativeStats
	cloudCookies := &cookieCloudAPI{store: nativeCookieCloud, login: nativeSiteLogin}
	rssRunner.cookieCloud = cloudCookies
	markAPI := &torrentMarkAPI{login: nativeSiteLogin, system: nativeSystemConfig, downloaders: nativeDownloaders}
	rssRunner.torrentMark = markAPI
	removalAPI := &torrentRemovalAPI{login: nativeSiteLogin, store: nativeTorrentRemovals, organizer: &organizer}
	rssRunner.torrentRemover = removalAPI
	transferAPI := torrentTransferAPI{organizer: &organizer, system: nativeSystemConfig, downloaders: nativeDownloaders, database: nativeUserDatabasePath, login: nativeSiteLogin}
	mux.HandleFunc("POST /api/v1/torrent-transfer/records/{id}/{action}", transferAPI.transferAction)
	rssRunner.torrentTransfer = &transferAPI
	mux.HandleFunc("GET /api/v1/torrent-transfer/schedule", transferAPI.schedule)
	mux.HandleFunc("GET /api/v1/torrent-transfer/batches/{id}", transferAPI.batchRecord)
	mux.HandleFunc("POST /api/v1/torrent-transfer/schedule/{control}", transferAPI.schedule)
	mux.HandleFunc("POST /api/v1/torrent-transfer/review", transferAPI.review)
	mux.HandleFunc("GET /api/v1/torrent-transfer/records/{id}", transferAPI.record)
	mux.HandleFunc("GET /api/v1/torrent-remover", removalAPI.serve)
	mux.HandleFunc("GET /api/v1/torrent-remover/records/{id}", removalAPI.serve)
	mux.HandleFunc("POST /api/v1/torrent-remover/{action}", removalAPI.serve)
	mux.HandleFunc("GET /api/v1/torrent-mark", markAPI.serve)
	mux.HandleFunc("POST /api/v1/torrent-mark/{action}", markAPI.serve)
	backup := newAutoBackupAPI(nativeAutoBackups, nativeSiteLogin, cfg.ApplicationConfigPath, cfg.DefaultCategoryPath, nativeUserDatabasePath, cfg.FrontendDist)
	rssRunner.autoBackup = backup
	mux.HandleFunc("GET /api/v1/backup", backup.serve)
	mux.HandleFunc("GET /api/v1/backup/runs/{id}", backup.serve)
	mux.HandleFunc("GET /api/v1/backup/runs/{id}/file", backup.serve)
	mux.HandleFunc("POST /api/v1/backup/{action}", backup.serve)
	mux.HandleFunc("POST /backup", backup.legacy)
	restore := backupRestoreAPI{login: nativeSiteLogin, path: cfg.ApplicationConfigPath}
	mux.HandleFunc("POST /api/v1/backup/restore", restore.serve)
	mux.HandleFunc("GET /api/v1/backup/restore/{id}", restore.serve)
	mux.HandleFunc("POST /api/v1/config/restore", restore.serve)
	mux.HandleFunc("GET /api/v1/cookie-cloud", cloudCookies.serve)
	mux.HandleFunc("GET /api/v1/cookie-cloud/runs/{id}", cloudCookies.serve)
	mux.HandleFunc("POST /api/v1/cookie-cloud/{action}", cloudCookies.serve)
	mux.HandleFunc("/api/v1/site-statistics", nativeStats.manage)
	mux.HandleFunc("/api/v1/site-statistics/", nativeStats.manage)
	mux.HandleFunc("GET /api/v1/site-statistics/overview", nativeStats.serveStatsRead)
	mux.HandleFunc("GET /api/v1/site-statistics/traffic", nativeStats.serveStatsTraffic)
	mux.HandleFunc("GET /api/v1/site-statistics/detail/{id}", nativeStats.serveStatsRead)
	mux.HandleFunc("GET /api/v1/site-statistics/ranking/{id}", nativeStats.serveStatsRead)
	mux.HandleFunc("GET /api/v1/site/statistics", nativeStats.compat)
	for _, suffix := range []string{"activity", "history", "seedinfo"} {
		mux.HandleFunc("POST /api/v1/site/statistics/"+suffix, nativeStats.compat)
	}
	mux.HandleFunc("/api/v1/site-signin", nativeSiteSignin.manage)
	mux.HandleFunc("/api/v1/site-signin/", nativeSiteSignin.manage)
	for _, path := range []string{"/telegram", "/synology", "/slack", "/wechat"} {
		if path == "/telegram" && !cfg.DisableLegacy && nativeNotifications != nil && nativeConfig != nil {
			receiver := telegramReceiver{store: nativeNotifications, settings: nativeConfig}
			mux.HandleFunc(path, receiver.webhook)
		} else {
			mux.HandleFunc(path, nativeSiteSignin.remoteHTTP)
		}
	}
	mux.HandleFunc("GET /api/v1/site-login", nativeSiteLogin.status)
	mux.HandleFunc("POST /api/v1/site-login/review", nativeSiteLogin.serveReview)
	mux.HandleFunc("POST /api/v1/site-login/requests", nativeSiteLogin.serveStart)
	mux.HandleFunc("GET /api/v1/site-login/requests", nativeSiteLogin.serveList)
	mux.HandleFunc("GET /api/v1/site-login/requests/{id}", nativeSiteLogin.serveDetail)
	mux.HandleFunc("GET /api/v1/site-login/batches/{id}", nativeSiteLogin.serveBatch)
	mux.HandleFunc("POST /api/v1/site-login/requests/{id}/input", nativeSiteLogin.serveInput)
	mux.HandleFunc("POST /api/v1/site-login/requests/{id}/stop", nativeSiteLogin.serveStop)
	mux.HandleFunc("GET /api/v1/sites", sites.serveList)
	mux.HandleFunc("POST /api/v1/sites", sites.create)
	mux.HandleFunc("GET /api/v1/sites/options", sites.serveOptions)
	mux.HandleFunc("GET /api/v1/sites/{id}", sites.serveDetail)
	mux.HandleFunc("PUT /api/v1/sites/{id}", sites.update)
	mux.HandleFunc("DELETE /api/v1/sites/{id}", sites.delete)
	mux.HandleFunc("POST /api/v1/sites/{id}/test", sites.testConnection)
	mux.HandleFunc("POST /api/v1/site/list", sites.siteFormHandler("get_sites", nil))
	mux.HandleFunc("POST /api/v1/site/favicon", nativeStats.siteDisplayForm)
	mux.HandleFunc("POST /api/v1/site/check", nativeStats.siteDisplayForm)
	mux.HandleFunc("POST /api/v1/site/info", sites.siteFormHandler("get_site", nil))
	mux.HandleFunc("POST /api/v1/site/update", sites.siteFormHandler("update_site", nil))
	mux.HandleFunc("POST /api/v1/site/delete", sites.siteFormHandler("del_site", nil))
	mux.HandleFunc("POST /api/v1/site/test", sites.siteFormHandler("test_site", nil))
	mux.HandleFunc("POST /api/v1/site/cookie/update", sites.serveCompatCookieUpdate)
	mux.HandleFunc("GET /api/v1/site/sites", sites.serveCompatAPISites)
	services := serviceOverviewService{
		client:      &http.Client{Transport: transport},
		configStore: nativeConfig, systemConfig: nativeSystemConfig, downloaders: nativeDownloaders,
		sites: nativeSites, catalogPath: cfg.SiteCatalogPath,
	}
	probe := configurationProbe{store: nativeConfig, databasePath: nativeUserDatabasePath, transport: transport}
	if nativeAuth != nil {
		mux.HandleFunc("POST /api/v1/config/test", probe.handler(nativeAuth))
	}
	mux.HandleFunc("GET /api/v1/services", services.serveList)
	mux.HandleFunc("POST /api/v1/services/{kind}/{id}/test", services.test)
	mux.HandleFunc("GET /api/v1/services/downloader/{id}", services.serveDownloaderConfig)
	mux.HandleFunc("GET /api/v1/services/downloader-options", services.serveDownloaderOptions)
	mux.HandleFunc("POST /api/v1/services/downloader", services.createDownloader)
	mux.HandleFunc("PUT /api/v1/services/downloader/{id}", services.updateDownloader)
	mux.HandleFunc("DELETE /api/v1/services/downloader/{id}", services.deleteDownloader)
	mux.HandleFunc("POST /api/v1/services/downloader/{id}/default", services.setDefaultDownloader)
	mux.HandleFunc("GET /api/v1/services/media/{id}", services.serveMediaConfig)
	mux.HandleFunc("PUT /api/v1/services/media/{id}", services.updateMediaConfig)
	notifications := notificationService{client: &http.Client{Transport: transport}, store: nativeNotifications, config: nativeConfig}
	businessMessages := &businessNotifications{organizer: &organizer, service: notifications}
	if organizationJobs != nil {
		businessMessages.queue = organizationJobs.BusinessEvents()
	} else if !cfg.DisableLegacy && nativeUserDatabasePath != "" {
		businessMessages.classicConfigPath = cfg.ApplicationConfigPath
		businessMessages.managedArchive = cfg.ManagedMediaArchive
	}
	mediaWebhooks := &mediaWebhookAPI{connection: mediaSyncAPI{auth: nativeAuth, config: nativeConfig, guards: organizationJobs, transport: transport, pureGo: cfg.DisableLegacy}, events: businessMessages.queue}
	if organizationJobs != nil {
		mediaWebhooks.store = organizationJobs.MediaWebhooks()
	}
	mux.HandleFunc("/api/v1/media-webhooks", mediaWebhooks.manage)
	mux.HandleFunc("/api/v1/media-webhooks/", mediaWebhooks.manage)
	for _, path := range []string{"/emby", "/jellyfin", "/plex"} {
		mux.HandleFunc(path, mediaWebhooks.receive)
		mux.HandleFunc(path+"/", mediaWebhooks.receive)
	}
	rssRunner.notifications = businessMessages
	mux.HandleFunc("GET /api/v1/notifications/events", businessMessages.list)
	mux.HandleFunc("POST /api/v1/notifications/events/{id}/dismiss", businessMessages.dismiss)
	if nativeNotifications != nil {
		mux.HandleFunc("GET /api/v1/notifications/center", notifications.center)
		mux.HandleFunc("POST /api/v1/message/client/info", notifications.channelForm("get_message_client"))
		mux.HandleFunc("POST /api/v1/message/client/options", notifications.serveLegacyOptions)
		mux.HandleFunc("POST /api/v1/message/client/update", notifications.channelForm("update_message_client"))
		mux.HandleFunc("POST /api/v1/message/client/status", notifications.channelForm("check_message_client"))
		mux.HandleFunc("POST /api/v1/message/client/delete", notifications.channelForm("delete_message_client"))
		mux.HandleFunc("POST /api/v1/message/client/test", notifications.channelForm("test_message_client"))
		mux.HandleFunc("POST /api/v1/message/custom/send", notifications.channelForm("send_custom_message"))
	}
	mux.HandleFunc("GET /api/v1/notifications", notifications.serveList)
	mux.HandleFunc("GET /api/v1/notifications/options", notifications.serveOptions)
	mux.HandleFunc("POST /api/v1/notifications", notifications.create)
	mux.HandleFunc("GET /api/v1/notifications/{id}", notifications.serveDetail)
	mux.HandleFunc("PUT /api/v1/notifications/{id}", notifications.update)
	mux.HandleFunc("PUT /api/v1/notifications/{id}/status", notifications.updateStatus)
	mux.HandleFunc("POST /api/v1/notifications/{id}/test", notifications.test)
	mux.HandleFunc("POST /api/v1/notifications/custom-message", notifications.sendCustomMessage)
	mux.HandleFunc("DELETE /api/v1/notifications/{id}", notifications.delete)
	plugins := pluginService{applicationConfigPath: cfg.ApplicationConfigPath, archiveContainer: backup.container, client: &http.Client{Transport: transport}, system: nativeSystemConfig, auth: nativeAuth, siteSignin: nativeSiteSignin}
	if cfg.DisableLegacy && organization.CopySupported && nativeSiteLogin != nil && organizationJobs != nil && nativeSystemConfig != nil {
		plugins.disk = &diskSpaceAPI{nativeSiteLogin, &organizationJobs.JobLocks, nativeSystemConfig, cfg.ApplicationConfigPath}
		plugins.autoSub = &autoSubAPI{nativeSiteLogin, organizationJobs, nativeSystemConfig, transport}
	} else if cfg.ManagedDiskSpace {
		if !organization.CopySupported || nativeSystemConfig == nil || nativeAuth == nil {
			return nil, fmt.Errorf("disk space worker requires the local configuration and a supported filesystem platform")
		}
		locks, err := organization.OpenJobLocks(nativeUserDatabasePath)
		if err != nil {
			return nil, fmt.Errorf("open disk space job locks: %w", err)
		}
		plugins.disk = &diskSpaceAPI{nativeSiteLogin, locks, nativeSystemConfig, cfg.ApplicationConfigPath}
	}
	if nativeSites != nil && nativeSystemConfig != nil && nativeDownloaders != nil {
		plugins.iyuu = &iyuuAPI{transfer: &transferAPI, transport: transport, downloads: &downloads}
		mux.HandleFunc("GET /api/v1/plugins/IYUUAutoSeed/overview", plugins.iyuu.overview)
		mux.HandleFunc("GET /api/v1/plugins/IYUUAutoSeed/partners", plugins.iyuu.partners)
		mux.HandleFunc("POST /api/v1/plugins/IYUUAutoSeed/bind", plugins.iyuu.bind)
		mux.HandleFunc("POST /api/v1/plugins/IYUUAutoSeed/matches", plugins.iyuu.matches)
		mux.HandleFunc("POST /api/v1/plugins/IYUUAutoSeed/seeds", plugins.iyuu.submitSeed)
		mux.HandleFunc("GET /api/v1/plugins/IYUUAutoSeed/seeds", plugins.iyuu.listSeeds)
	}
	if cfg.ManagedMTeamFeed && (nativeSites == nil || nativeSystemConfig == nil) {
		return nil, fmt.Errorf("M-Team RSS requires the local site and plugin settings")
	}
	if (cfg.DisableLegacy || cfg.ManagedMTeamFeed) && nativeSites != nil && nativeSystemConfig != nil {
		if cfg.DisableLegacy && nativeDownloaders != nil && nativeSiteLogin != nil {
			plugins.helper = &downloaderHelperAPI{transfer: &transferAPI, downloads: &downloads}
		}
		plugins.mteamFeed = newMTeamFeed(nativeSystemConfig, nativeSites, nativeConfig, siteLimits, transport)
	}
	plugins.cookieCloud = cloudCookies
	plugins.torrentMark = markAPI
	plugins.torrentTransfer = &transferAPI
	plugins.torrentRemover = removalAPI
	plugins.doubanSync = &doubanSyncAPI{runner: rssRunner, plugins: &plugins, subscriptions: subscriptions, login: nativeSiteLogin, pause: waitDouban}
	nativeSiteSignin.douban = plugins.doubanSync
	plugins.archiveMedia = &mediaSync
	plugins.managedArchive = cfg.ManagedMediaArchive && !cfg.DisableLegacy
	if plugins.managedArchive && (nativeAuth == nil || !plugins.nativeArchiveRunner(mediaarchive.Plugin)) {
		return nil, fmt.Errorf("media archive requires local configuration, a user database and a supported filesystem")
	}
	rssRunner.archivePlugin = &plugins
	plugins.autoBackup = backup
	plugins.syncTimer = &organizer
	movieLikes := &movieLikeAPI{organizer: &organizer, system: nativeSystemConfig, transport: transport}
	if organizationJobs != nil {
		movieLikes.queue = organizationJobs.MovieLike()
	}
	if nativeSystemConfig != nil {
		plugins.movieLike = movieLikes
	}
	rssRunner.movieLike = movieLikes
	mux.HandleFunc("/api/v1/movie-like", movieLikes.manage)
	mux.HandleFunc("/api/v1/movie-like/", movieLikes.manage)
	mediaDelete := &mediaSyncDeleteAPI{organizer: &organizer, system: nativeSystemConfig, transport: transport}
	if organizationJobs != nil {
		mediaDelete.queue = organizationJobs.MediaSyncDelete()
	}
	if nativeSystemConfig != nil {
		plugins.mediaSyncDelete = mediaDelete
	}
	rssRunner.mediaSyncDelete = mediaDelete
	mux.HandleFunc("/api/v1/media-sync-delete", mediaDelete.manage)
	mux.HandleFunc("/api/v1/media-sync-delete/", mediaDelete.manage)
	playbackLimiter := &speedLimiterAPI{organizer: &organizer, system: nativeSystemConfig, transport: transport}
	if organizationJobs != nil {
		playbackLimiter.queue = organizationJobs.SpeedLimiter()
	}
	if nativeSystemConfig != nil {
		plugins.speedLimiter = playbackLimiter
	}
	rssRunner.speedLimiter = playbackLimiter
	mux.HandleFunc("/api/v1/speed-limiter", playbackLimiter.manage)
	mux.HandleFunc("/api/v1/speed-limiter/", playbackLimiter.manage)
	eventWebhooks := &eventWebhookAPI{organizer: &organizer, system: nativeSystemConfig, queue: businessMessages.queue, transport: transport}
	if nativeSystemConfig != nil {
		plugins.eventWebhook = eventWebhooks
	}
	rssRunner.eventWebhook = eventWebhooks
	mux.HandleFunc("/api/v1/event-webhooks", eventWebhooks.manage)
	mux.HandleFunc("/api/v1/event-webhooks/", eventWebhooks.manage)
	nativeMediaRefresh := &mediaRefreshAPI{organizer: &organizer, system: nativeSystemConfig, connection: mediaSync}
	if organizationRecords != nil {
		nativeMediaRefresh.queue = organizationRecords.MediaRefresh()
	}
	if nativeSystemConfig != nil {
		plugins.mediaRefresh = nativeMediaRefresh
	}
	rssRunner.mediaRefresh = nativeMediaRefresh
	mux.HandleFunc("GET /api/v1/library/refresh", nativeMediaRefresh.status)
	mux.HandleFunc("POST /api/v1/library/refresh/{action}", nativeMediaRefresh.manual)
	mux.HandleFunc("GET /api/v1/library/refresh/jobs/{id}", nativeMediaRefresh.record)
	mux.HandleFunc("POST /api/v1/library/refresh/jobs/{id}/stop", nativeMediaRefresh.stop)
	mediaRefreshFallback := func(w http.ResponseWriter, r *http.Request) {
		if _, ok := nativeMediaRefresh.authorize(w, r); !ok {
			return
		}
		writeAPIError(w, 405, 405, "unsupported native media refresh method or action")
	}
	mux.HandleFunc("/api/v1/library/refresh", mediaRefreshFallback)
	mux.HandleFunc("/api/v1/library/refresh/", mediaRefreshFallback)
	nativeScraper := &intakeScraper{organizer: &organizer, system: nativeSystemConfig, transport: transport}
	rssRunner.scraper = nativeScraper
	nativeLibrary := &libraryScraper{intake: nativeScraper}
	mux.HandleFunc("GET /api/v1/organization/recovery-objects", organizer.serveRecoveryStatus)
	mux.HandleFunc("POST /api/v1/organization/recovery-objects/browse", organizer.serveRecoveryBrowse)
	mux.HandleFunc("POST /api/v1/organization/recovery-objects/preview", organizer.serveRecoveryPreview)
	mux.HandleFunc("POST /api/v1/organization/recovery-objects/disposals", organizer.serveRecoveryCreate)
	mux.HandleFunc("GET /api/v1/organization/recovery-objects/disposals/{id}", organizer.serveRecoveryRecord)
	mux.HandleFunc("POST /api/v1/organization/recovery-objects/disposals/{id}/{action}", organizer.serveRecoveryRecord)
	rssRunner.library = nativeLibrary
	if nativeSystemConfig != nil {
		plugins.library = nativeLibrary
	}
	mux.HandleFunc("GET /api/v1/organization/library-scraper", nativeLibrary.serveStatus)
	mux.HandleFunc("POST /api/v1/organization/library-scraper/preview", nativeLibrary.servePreview)
	mux.HandleFunc("POST /api/v1/organization/library-scraper/jobs", nativeLibrary.serveCreate)
	mux.HandleFunc("POST /api/v1/organization/library-scraper/event", nativeLibrary.serveScrapeEvent)
	mux.HandleFunc("GET /api/v1/organization/library-scraper/jobs/{id}", nativeLibrary.serveJob)
	mux.HandleFunc("POST /api/v1/organization/library-scraper/jobs/{id}/cancel", nativeLibrary.serveCancel)
	mux.HandleFunc("GET /api/v1/organization/library-scraper/outputs/{output}", nativeLibrary.serveOutput)
	mux.HandleFunc("POST /api/v1/organization/library-scraper/outputs/{output}/{action}", nativeLibrary.serveOutput)
	mux.HandleFunc("GET /api/v1/organization/scraper", nativeScraper.serveStatus)
	mux.HandleFunc("PUT /api/v1/organization/scraper/options", nativeScraper.saveOptions)
	mux.HandleFunc("PUT /api/v1/organization/video-metadata", nativeScraper.setVideoMetadata)
	mux.HandleFunc("PUT /api/v1/organization/scraper/enabled", nativeScraper.setEnabled)
	nativeSubtitles := &subtitleAPI{organizer: &organizer, transport: transport}
	nativeOpenSubtitles := &openSubtitleAPI{subtitle: nativeSubtitles, system: nativeSystemConfig, transport: transport, browser: nativeBrowser}
	if organizationJobs != nil {
		nativeSubtitles.queue = organizationJobs.Subtitles()
	}
	if nativeSystemConfig != nil {
		plugins.subtitles = nativeSubtitles
		rssRunner.subtitles = nativeSubtitles
		plugins.openSubtitles = nativeOpenSubtitles
		rssRunner.openSubtitles = nativeOpenSubtitles
	}
	mux.HandleFunc("/api/v1/open-subtitles", nativeOpenSubtitles.manage)
	mux.HandleFunc("/api/v1/open-subtitles/", nativeOpenSubtitles.manage)
	progress := taskProgressAPI{organizer: &organizer, media: mediaSync, login: nativeSiteLogin, search: searchRuns, auth: nativeAuth}
	mux.HandleFunc("POST /api/v1/system/progress", progress.poll)
	logs := runtimeLogAPI{auth: nativeAuth, log: cfg.RunLog}
	mux.HandleFunc("GET /api/v1/system/logs", logs.snapshot)
	mux.HandleFunc("GET /stream-logging", logs.stream)
	mux.HandleFunc("GET /stream-progress", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("type") == "mediasync" {
			mediaSync.streamProgress(w, r)
			return
		}
		if kind := r.URL.Query().Get("type"); kind == "search" || kind == "filetransfer" {
			progress.streamActivity(w, r, kind)
			return
		}
		nativeSiteLogin.legacyProgress(w, r)
	})
	mux.HandleFunc("/api/v1/media/subtitle/download", nativeSubtitles.legacySubtitle)
	mux.HandleFunc("/api/v1/media/subtitle/download/", nativeSubtitles.legacySubtitle)
	mux.HandleFunc(subtitleRequestsBase, nativeSubtitles.serveRequests)
	mux.HandleFunc(subtitleRequestsBase+"/", nativeSubtitles.serveRequests)
	if cfg.ManagedIndexerPlugins && nativeSystemConfig == nil {
		return nil, fmt.Errorf("managed indexers require the local application database")
	}
	if nativeSystemConfig != nil {
		plugins.indexers = &nativeIndexerPlugins{system: nativeSystemConfig, transport: transport, ownsRuntime: cfg.DisableLegacy || cfg.ManagedIndexerPlugins}
		rssRunner.indexerPlugins = plugins.indexers
	}
	if cfg.HostsPath != "" {
		plugins.hosts = &nativeHostsPlugin{path: cfg.HostsPath}
	}
	nativeCF := &cloudflareAPI{store: nativeCloudflare, organizer: &organizer, hosts: plugins.hosts, root: cfRoot(cfg.ApplicationConfigPath), transport: transport}
	if nativeCloudflare != nil {
		plugins.cloudflare = nativeCF
		rssRunner.cloudflare = nativeCF
		nativeSiteSignin.cloudflare = nativeCF
	}
	mux.HandleFunc("/api/v1/cloudflare", nativeCF.manage)
	mux.HandleFunc("/api/v1/cloudflare/", nativeCF.manage)
	if nativeAuth != nil {
		mux.HandleFunc("POST /api/v1/sync/file/hardlinks", plugins.hardlinkForm(fileHardlinks, "filepath"))
		mux.HandleFunc("POST /api/v1/sync/directory/hardlink", plugins.hardlinkForm(dirHardlink, "dirpath"))
	}
	commandHandlers := map[string]http.HandlerFunc{"pt_info": downloads.serveProgress, "person_medias": mediaDetails.servePersonCredits, "media_person": mediaDetails.servePeople}
	if nativeAuth != nil && nativeDownloaders != nil {
		profiles := downloaderConfigurationAPI{store: nativeDownloaders, system: nativeSystemConfig, sites: nativeSites, authentication: nativeAuth, client: &http.Client{Transport: transport}}
		for cmd := range downloaderPagePaths {
			commandHandlers[cmd] = profiles.clientHandler(cmd, true)
		}
		commandHandlers["default_downloader"] = profiles.clientHandler("default_downloader", true)
		for _, cmd := range []string{"get_download_setting", "update_download_setting", "delete_download_setting", "get_download_dirs", "default_download_setting"} {
			commandHandlers[cmd] = profiles.profileHandler(cmd)
		}
	}
	if nativeAuth != nil && nativeWords != nil {
		commandHandlers["name_test"] = serviceDiagnostic(nameTest.testName).classic(nativeAuth)
		commandHandlers["rule_test"] = serviceDiagnostic(ruleTest.testRule).classic(nativeAuth)
	}
	if nativeAuth != nil && nativeRSSTasks != nil && nativeRSSParsers != nil {
		api := rssTaskAPI{tasks: nativeRSSTasks, parsers: nativeRSSParsers, filters: nativeFilters}
		reader := rssArticleReader{preview: rssRunner.preview, names: rssNames}
		for cmd := range rssArticleCommands {
			commandHandlers[cmd] = reader.handler(nativeAuth, cmd)
		}
		for cmd := range rssManagementPaths {
			commandHandlers[cmd] = api.managementHandler(nativeAuth, cmd)
		}
	}
	if cfg.DisableLegacy && nativeAuth != nil && nativeRSSTasks != nil {
		for _, cmd := range []string{"run_userrss", "rss_articles_download"} {
			commandHandlers[cmd] = rssRunner.classicExecution(cmd)
		}
	}
	if cfg.DisableLegacy && nativeAuth != nil && subscriptionRunner.planner.search != nil {
		commandHandlers["refresh_rss"] = subscriptionRunner.classicPageSearch
	}
	if nativeAuth != nil && subscriptions.systemConfig != nil && subscriptions.databasePath != "" {
		for cmd := range subscriptionPageCommands {
			commandHandlers[cmd] = subscriptions.subscriptionPageHandler(nativeAuth, cmd)
		}
	}
	if nativeAuth != nil && nativeWords != nil {
		api := customWordsAPI{store: nativeWords, auth: nativeAuth, config: nativeConfig, transport: transport}
		for cmd, action := range wordPageActions {
			commandHandlers[cmd] = api.wordHandler(action)
		}
	}
	if nativeAuth != nil && nativeNotifications != nil {
		for cmd := range notificationPageOperations {
			commandHandlers[cmd] = notifications.channelPage(nativeAuth, cmd)
		}
	}
	if nativeAuth != nil && nativeConfig != nil {
		directoryConfig := configurationAPI{store: nativeConfig, path: cfg.ApplicationConfigPath, authentication: nativeAuth}
		commandHandlers["delete_files"] = organizer.mediaRemovalCommand(false, "")
		commandHandlers["delete_history"] = organizer.mediaRemovalCommand(true, "")
		commandHandlers["rename_file"] = organizer.serveFileRename
		for cmd, handlers := range map[string][2]http.HandlerFunc{
			"rename":            {organizer.serveLegacyRenamePreview, organizer.serveLegacyRename},
			"rename_udf":        {organizer.serveLegacyCustomPreview, organizer.serveLegacyCustomRename},
			"re_identification": {organizer.serveLegacyRedoPreview, organizer.serveLegacyRedo},
		} {
			commandHandlers[cmd] = identificationCommand(handlers[0], handlers[1])
		}
		commandHandlers["update_directory"] = directoryConfig.updateDirectory
		commandHandlers["update_config"] = directoryConfig.update
		systemSettings := configurationAPI{authentication: nativeAuth, system: nativeSystemConfig}
		commandHandlers["set_system_config"] = systemSettings.setSystem
		commandHandlers["save_user_script"] = systemSettings.webCustomization
		commandHandlers["get_sub_path"] = paths.serveHTTP
		categories := mediaCategoryAPI{config: nativeConfig, configPath: cfg.ApplicationConfigPath, defaultPath: cfg.DefaultCategoryPath}
		for _, op := range []string{"get_categories", "get_category_config", "update_category_config"} {
			commandHandlers[op] = categories.policyHandler(nativeAuth, op)
		}
		mux.HandleFunc("GET /api/v1/media/category/current", categories.policyHandler(nativeAuth, "current"))
		mux.HandleFunc("POST /api/v1/media/category/select", categories.policyHandler(nativeAuth, "select"))
	}
	if nativeAuth != nil && nativeFilters != nil {
		api := filterConfigurationAPI{store: nativeFilters, authentication: nativeAuth}
		for command := range filterPageActions {
			commandHandlers[command] = api.classicHandler(command)
		}
	}
	if nativeAuth != nil && nativeDownloaders != nil {
		batch := classicWebDownloads{downloads, organizer.recognition, cfg.ApplicationConfigPath}
		commandHandlers["download_torrent"] = batch.batchHandler
		mux.HandleFunc("POST /api/v1/downloads/upload", batch.uploadHandler)
		if cfg.DisableLegacy {
			mux.HandleFunc("POST /upload", batch.uploadHandler)
		}
		page := classicDownloadPage{downloads, titleCatalog}
		for _, command := range []string{"pt_start", "pt_stop", "pt_remove", "get_downloading", "get_downloaded"} {
			commandHandlers[command] = page.handler(command)
		}
	}
	if cfg.DisableLegacy && nativeAuth != nil {
		commandHandlers["refresh_process"] = progress.poll
		registerSystemMaintenance(mux, commandHandlers, nativeAuth, maintenance)
		classicSearch := classicSearchAPI{catalog: titleCatalog, search: search.native, path: cfg.ApplicationConfigPath}
		mux.HandleFunc("POST /api/v1/search/keyword", classicSearch.serve)
		commandHandlers["search"] = classicSearch.serve
		classicWeb := classicWebDownloads{downloads, organizer.recognition, cfg.ApplicationConfigPath}
		for _, entry := range []struct {
			path, command string
			byID          bool
		}{{"search", "download", true}, {"item", "download_link", false}} {
			handler := classicWeb.handler(entry.byID)
			mux.HandleFunc("POST /api/v1/download/"+entry.path, handler)
			commandHandlers[entry.command] = handler
		}
		services := manualServiceAPI{auth: nativeAuth, search: subscriptionRunner, jobs: mediaSync.manualJobs, configPath: cfg.ApplicationConfigPath}
		mux.HandleFunc("POST /api/v1/service/run", services.serve)
		mux.HandleFunc("POST /api/v1/organization/downloads/run", services.serve)
		mux.HandleFunc("GET /api/v1/organization/downloads/chat/{job}", nativeSiteSignin.transferApproval)
		mux.HandleFunc("POST /api/v1/organization/downloads/chat/{job}", nativeSiteSignin.transferApproval)
		commandHandlers["sch"] = services.serve
	} else {
		mux.HandleFunc("POST /api/v1/organization/downloads/run", func(w http.ResponseWriter, r *http.Request) {
			writeAPIError(w, 409, 409, "请在独立 Go 服务中运行下载文件转移")
		})
	}
	if nativeWords != nil {
		for op := range mediaPageCommands {
			commandHandlers[op] = titleCatalog.mediaPageHandler(op)
		}
		commandHandlers["media_info"] = titleCatalog.serveClassicInfo
		commandHandlers["get_recommend"] = titleCatalog.serveRecommendationList
		commandHandlers["search_media_infos"] = titleCatalog.serve
	}
	if nativeAuth != nil || cfg.DisableLegacy {
		mux.HandleFunc("POST /api/v1/library/sync/start", mediaSync.compatSyncStart)
		commandHandlers["get_search_result"] = readSavedSearch
		commandHandlers["start_mediasync"] = mediaSync.compatSyncStart
		commandHandlers["mediasync_state"] = mediaSync.compatSyncStatus
	}
	if nativeAuth != nil {
		if search.native != nil {
			indexers := indexerPageAPI{service: subscriptions, search: search.native}
			for _, op := range []string{"get_indexers", "get_indexer_statistics", "list_site_resources"} {
				commandHandlers[op] = indexers.handler(op, nativeAuth)
			}
			mux.HandleFunc("GET /api/v1/site/browse/options", indexers.handler("configured_indexers", nativeAuth))
		}
		for _, action := range []string{"version", "net_test", "get_system_processes"} {
			commandHandlers[action] = systemTools.diagnosticHandler(nativeAuth, action)
		}
		mux.HandleFunc("GET /api/v1/service/network/targets", systemTools.diagnosticHandler(nativeAuth, "network_targets"))
		for _, action := range []string{"get_users", "user_manager", "get_top_menus", "get_user_menus", "auth_user_level"} {
			commandHandlers[action] = nativeAuth.accountHandler(action)
		}
		commandHandlers["logout"] = nativeAuth.logout
		for action := range siteFormActions {
			commandHandlers[action] = sites.siteFormHandler(action, nativeAuth)
		}
		selected := manualServiceAPI{auth: nativeAuth, jobs: mediaSync.manualJobs, configPath: cfg.ApplicationConfigPath}
		commandHandlers["run_directory_sync"] = selected.selectedDirectories
		mux.HandleFunc("POST /api/v1/organization/sync/run", selected.selectedDirectories)
		for cmd, action := range syncPathCommands {
			commandHandlers[cmd] = organizer.syncPathHandler(action)
		}
		for op := range transferRecordCommands {
			commandHandlers[op] = transferHistory.classicHandler(nativeAuth, organizationRecords, op)
		}
		commandHandlers["test_connection"] = probe.handler(nativeAuth)
		clearTransferRecords := func(history bool) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				if !(configurationAPI{authentication: nativeAuth}).requireAdministrator(w, r) {
					return
				}
				if history {
					if err := transfercache.ClearHistory(r.Context(), cfg.ApplicationConfigPath); err != nil {
						writeAPIError(w, 503, 503, "媒体整理历史清理失败")
						return
					}
					writeJSON(w, 200, map[string]any{"code": 0, "result": true})
					return
				}
				if err := transfercache.Clear(r.Context(), cfg.ApplicationConfigPath); err != nil {
					writeAPIError(w, 503, 503, "文件转移缓存清理失败")
					return
				}
				if r.URL.Path == "/do" {
					writeJSON(w, 200, map[string]any{"code": 0})
					return
				}
				writeJSON(w, 200, map[string]any{"code": 0, "success": true, "message": "", "data": map[string]any{}})
			}
		}
		commandHandlers["truncate_blacklist"] = clearTransferRecords(false)
		commandHandlers["truncate_transfer_history"] = clearTransferRecords(true)
		mux.HandleFunc("POST /api/v1/organization/cache/empty", commandHandlers["truncate_blacklist"])
		commandHandlers["get_library_playhistory"] = dashboard.serveActivity
		if nativeAuth != nil && nativeSystemConfig != nil {
			for op := range dashboardCommands {
				commandHandlers[op] = dashboard.commandHandler(op)
			}
			mux.HandleFunc("PUT /api/v1/dashboard/modules", dashboard.commandHandler(saveLibraryDisplay))
		}
	}
	mux.HandleFunc("POST /api/v1/plugin/apps", plugins.serveNativeLegacyPluginApps)
	for _, action := range []string{"install", "uninstall", "config", "status"} {
		mux.Handle("POST /api/v1/plugin/"+action, plugins.metadataLegacyRoute(action))
	}
	installedList := plugins.metadataLegacyListRoute()
	mux.Handle("POST /api/v1/plugin/list", installedList)
	commandHandlers["get_plugin_apps"] = plugins.serveNativeLegacyPluginApps
	commandHandlers["get_plugins_conf"] = installedList.ServeHTTP
	mux.HandleFunc("POST /api/v1/plugin/page", plugins.legacyPage)
	mux.HandleFunc("/api/v1/plugin/page/action", plugins.legacyPageAction)
	mux.HandleFunc("/do", plugins.legacyCommandRoutes(commandHandlers, brushAdmin, subscriptions, nativeSiteLogin.legacyAction(nativeStats.legacyAction(nativeSubtitles.legacyAction(nativeLibrary.serveLegacyScrape)))))
	mux.HandleFunc("GET /api/v1/plugins", plugins.serveNativePluginCatalog)
	mux.HandleFunc("POST /api/v1/plugins/{id}/install", plugins.install)
	mux.HandleFunc("GET /api/v1/plugins/{id}/page", plugins.servePage)
	mux.HandleFunc("DELETE /api/v1/plugins/{id}/page/records", plugins.deletePageRecord)
	mux.HandleFunc("GET /api/v1/plugins/{id}", plugins.serveConfig)
	mux.HandleFunc("PUT /api/v1/plugins/{id}", plugins.updateConfig)
	mux.HandleFunc("DELETE /api/v1/plugins/{id}", plugins.uninstall)
	registerAPIDocumentation(mux, cfg.FrontendDist)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeAPIError(w, 404, 404, "API 路径或请求方法不存在")
	})

	if cfg.FrontendDist != "" {
		staticHandler, err := spaHandler(cfg.FrontendDist)
		if err != nil {
			return nil, err
		}
		mux.Handle("/", staticHandler)
	} else {
		mux.HandleFunc("/", func(response http.ResponseWriter, request *http.Request) {
			if request.Method != http.MethodGet {
				response.Header().Set("Allow", http.MethodGet)
				writeJSON(response, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
				return
			}
			writeJSON(response, http.StatusOK, map[string]string{
				"service": "nas-tools-go",
				"version": version,
			})
		})
	}

	var handler http.Handler = nativeOpenSubtitles.reservePlugin(movieLikes.reservePlugin(mediaDelete.reservePlugin(playbackLimiter.reservePlugin(nativeMediaRefresh.reservePlugin(mux)))))
	if nativeAuth != nil {
		handler = nativeAuth.protectAPI(handler)
	}
	if cfg.HostsPath != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		var result customhosts.Result
		var err error
		if nativeCF.store != nil {
			result, err = nativeCF.restoreHosts(ctx, nativeSystemConfig)
		} else {
			result, err = restoreNativeHosts(ctx, nativeSystemConfig, cfg.HostsPath)
		}
		cancel()
		if err != nil {
			return nil, fmt.Errorf("restore native CustomHosts: %w", err)
		}
		if result.Applied {
			plugins.hosts.active = true
			slog.Info("native CustomHosts restored", "invalid_lines", len(result.Invalid), "legacy_block", result.LegacyBlock)
		}
	}
	*runnerOut = rssRunner
	return logging(handler), nil
}

//go:embed robots.txt
var robotsPolicy string

func serveRobots(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodPost:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		http.ServeContent(w, r, "robots.txt", time.Time{}, strings.NewReader(robotsPolicy))
	case http.MethodOptions:
		w.Header().Set("Allow", "GET, HEAD, POST, OPTIONS")
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "GET, HEAD, POST, OPTIONS")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func health(response http.ResponseWriter, _ *http.Request) {
	writeJSON(response, http.StatusOK, map[string]string{
		"status":  "ok",
		"service": "nas-tools-go",
		"version": version,
	})
}

func writeJSON(response http.ResponseWriter, status int, value any) {
	if _, classic := response.(identificationCommandWriter); classic {
		if reply, ok := value.(map[string]any); ok {
			reply["retcode"] = reply["code"]
			message, _ := reply["message"].(string)
			reply["retmsg"] = message
		}
	}
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(status)
	if err := json.NewEncoder(response).Encode(value); err != nil {
		slog.Error("cannot encode response", "error", err)
	}
}

func logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		started := time.Now()
		next.ServeHTTP(response, request)
		slog.Info("HTTP request", "method", request.Method, "path", request.URL.Path, "duration", time.Since(started))
	})
}

func spaHandler(root string) (http.Handler, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("frontend distribution: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("frontend distribution is not a directory: %s", root)
	}

	fileServer := http.FileServer(http.Dir(root))
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requested := filepath.Join(root, filepath.Clean(request.URL.Path))
		if _, err := os.Stat(requested); err == nil {
			fileServer.ServeHTTP(response, request)
			return
		} else if !os.IsNotExist(err) {
			http.Error(response, "cannot read frontend asset", http.StatusInternalServerError)
			return
		}

		index, err := fs.ReadFile(os.DirFS(root), "index.html")
		if err != nil {
			http.Error(response, "frontend is unavailable", http.StatusNotFound)
			return
		}
		response.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = response.Write(index)
	}), nil
}
