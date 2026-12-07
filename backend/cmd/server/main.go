package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/0xforee/nas-tools/backend/internal/mediaserver"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/batchdownload"
	"github.com/0xforee/nas-tools/backend/internal/builtinindexer"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/database"
	"github.com/0xforee/nas-tools/backend/internal/dbinit"
	"github.com/0xforee/nas-tools/backend/internal/downloadhistory"
	"github.com/0xforee/nas-tools/backend/internal/downloadpaths"
	"github.com/0xforee/nas-tools/backend/internal/externalindexer"
	"github.com/0xforee/nas-tools/backend/internal/filetransfer"
	"github.com/0xforee/nas-tools/backend/internal/filterconfig"
	"github.com/0xforee/nas-tools/backend/internal/httpserver"
	"github.com/0xforee/nas-tools/backend/internal/maintenance"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
	"github.com/0xforee/nas-tools/backend/internal/mediasync"
	"github.com/0xforee/nas-tools/backend/internal/notificationtemplate"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/pan115"
	"github.com/0xforee/nas-tools/backend/internal/pikpak"
	"github.com/0xforee/nas-tools/backend/internal/pluginpage"
	"github.com/0xforee/nas-tools/backend/internal/recognitioncache"
	"github.com/0xforee/nas-tools/backend/internal/rsstaskconfig"
	"github.com/0xforee/nas-tools/backend/internal/runlog"
	"github.com/0xforee/nas-tools/backend/internal/searchresults"
	"github.com/0xforee/nas-tools/backend/internal/sitestats"
	"github.com/0xforee/nas-tools/backend/internal/torrenttransfer"
	"github.com/0xforee/nas-tools/backend/internal/transfercache"
	"github.com/0xforee/nas-tools/backend/internal/transferhistory"
)

// Official builds set this from the repository's VERSION file at link time.
var releaseVersion = "dev"

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Fprintln(os.Stdout, releaseVersion)
		return
	}
	if err := configureInstallation(); err != nil {
		slog.Error("installation configuration failed", "error", err)
		os.Exit(1)
	}
	if len(os.Args) > 1 && os.Args[1] == "legacy-web-args" {
		ipv4 := len(os.Args) == 3 && os.Args[2] == "ipv4"
		if len(os.Args) != 2 && !ipv4 {
			os.Exit(2)
		}
		if err := config.LegacyWebArgs(config.ApplicationPath(), ipv4, os.Stdout); err != nil {
			slog.Error("web settings unavailable", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		cfg, err := config.FromEnv()
		if err == nil {
			err = healthcheck(context.Background(), cfg)
		}
		if err != nil {
			slog.Error("health check failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "system-update" {
		if err := maintenance.UpdateCommand(context.Background(), config.ApplicationPath(), os.Stdout); err != nil {
			slog.Error("package update result unavailable", "error", err)
			os.Exit(1)
		}
		return
	}

	if len(os.Args) == 3 && os.Args[1] == "video-probe" {
		if err := mediameta.VideoProbeCommand(context.Background(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("video metadata probe failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "organizer-events" {
		if err := httpserver.OrganizerEventsCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("organizer event dispatcher unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "classic-media-refresh" {
		if err := httpserver.ClassicMediaRefreshCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("classic media refresh unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "classic-webhook" || os.Args[1] == "classic-subtitle" || os.Args[1] == "classic-open-subtitles") {
		if err := httpserver.ClassicPluginCommand(context.Background(), config.ApplicationPath(), os.Args[1], os.Stdin, os.Stdout); err != nil {
			slog.Error("classic plugin delivery unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "batch-intersection" {
		if batchdownload.Intersect(os.Stdin, os.Stdout) != nil {
			slog.Error("invalid missing episodes")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "batch-download" {
		if batchdownload.Command(os.Stdin, os.Stdout) != nil {
			slog.Error("invalid batch download")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "recognition-cache" {
		if err := recognitioncache.Command(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("recognition cache unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "rss-scan" {
		if err := httpserver.ClassicRSSScanCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("RSS scan unavailable")
			os.Exit(1)
		}
		return
	}

	if len(os.Args) == 2 && os.Args[1] == "removal-task-scheduler" {
		if err := httpserver.RemovalTimerCommand(config.ApplicationPath(), os.Stdin); err != nil {
			slog.Error("automatic torrent removal scheduler unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "media-cache" {
		if err := mediasync.LegacyReadCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("media index unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "organization-target" {
		if err := httpserver.ClassicTargetCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("media target planning failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "transfer-media-tree" {
		if err := organization.ClassicTreeCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("media directory transfer failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "install-organized-file" {
		if err := organization.ClassicInstallCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("organized file transfer failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "transfer-companions" {
		if err := organization.CompanionCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("companion file transfer failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "transfer-file" {
		if err := filetransfer.Command(context.Background(), os.Stdin, os.Stdout); err != nil {
			slog.Error("invalid file transfer request")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "direct-sync-event" {
		if err := organization.DirectSyncEventCommand(context.Background(), config.ApplicationPath(), os.Stdin); err != nil {
			slog.Error("directory sync event failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "sync-selected" {
		if err := httpserver.DirectoryRunCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("directory synchronization failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "run-sync-directories" {
		if err := organization.ManualSyncRunCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("directory synchronization failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "cleanup-moved-source" {
		if err := organization.ClassicCleanupCommand(context.Background(), os.Stdin, os.Stdout); err != nil {
			slog.Error("清理整理源目录失败", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "recognition-intake" || os.Args[1] == "locate-disc") {
		if err := organization.RecognitionIntakeCommand(context.Background(), config.ApplicationPath(), os.Args[1], os.Stdin, os.Stdout); err != nil {
			slog.Error("recognized media selection failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "scan-sync-directories" {
		if err := organization.ManualSyncScanCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("directory sync inventory failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "media-sync" {
		if err := httpserver.MediaSyncCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("media library sync failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "sync-paths" {
		if err := httpserver.SyncPathCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("sync paths unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "transfer-records" {
		if err := httpserver.TransferRecordsCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("transfer records unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "library-dashboard" {
		if err := httpserver.LibraryDashboardCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("library dashboard unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "media-activity" {
		if err := httpserver.MediaActivityCommand(context.Background(), config.ApplicationPath(), os.Stdout); err != nil {
			slog.Error("media activity unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "hardlink-lookup" {
		if err := httpserver.HardlinkCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("hard link lookup unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "rss-management" {
		if err := httpserver.RSSManagementCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("RSS management unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "subscription-page" {
		if err := httpserver.SubscriptionPageCommand(context.Background(), config.ApplicationPath(), os.Args[3], os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("subscription page unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "subscription-calendar" {
		if err := httpserver.SubscriptionCalendarCommand(context.Background(), config.ApplicationPath(), os.Args[3], os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("subscription calendar unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "removal-tasks" {
		if err := httpserver.RemovalTasksCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("automatic torrent removal unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "brush-tasks" {
		if err := httpserver.BrushTasksCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("brush task management unavailable", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "brush-rss-scheduler" {
		if err := httpserver.BrushRSSScheduleCommand(config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("brush RSS scheduler unavailable", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "brush-scheduler" {
		if err := httpserver.BrushScheduleCommand(config.ApplicationPath(), os.Stdin); err != nil {
			slog.Error("brush maintenance scheduler unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "brush-account" {
		if err := httpserver.BrushAccountCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("brush maintenance accounting unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "brush-maintenance" {
		if err := httpserver.BrushMaintenanceCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("brush maintenance plan unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "brush-fraction" || os.Args[1] == "brush-whole" || os.Args[1] == "brush-admission") {
		if err := httpserver.BrushSubmitCommand(context.Background(), config.ApplicationPath(), os.Args[1], os.Stdin, os.Stdout); err != nil {
			slog.Error("brush download unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "brush-download" {
		if err := httpserver.BrushDownloadCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("brush download accounting unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "brush-scan" {
		if err := httpserver.BrushScanCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("brush RSS scan unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "brush-detail" {
		if err := httpserver.BrushDetailCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("brush detail unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "site-feed" {
		if err := httpserver.SiteFeedCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("site RSS unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "rss-history" {
		if err := rsstaskconfig.Command(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("RSS history unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "subscription-progress" {
		if err := httpserver.ClassicSubscriptionCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("subscription progress unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "classic-transfer" {
		if err := httpserver.ClassicTransferCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("classic transfer unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "download-paths" {
		if err := downloadpaths.Command(os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("download directories unavailable", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "pikpak-client" {
		if err := pikpak.ClassicCommand(context.Background(), os.Args[2], os.Stdin, os.Stdout, nil); err != nil {
			slog.Error("PikPak operation failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "pan115-client" {
		if err := pan115.ClassicCommand(context.Background(), os.Args[2], os.Stdin, os.Stdout, nil); err != nil {
			slog.Error("115 operation failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "classic-download" {
		if err := httpserver.ClassicDownloadCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("classic download unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "transfer-cache" {
		if err := transfercache.Command(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("transfer cache unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "transfer-history" {
		if err := transferhistory.Command(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("transfer history unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "download-history" {
		if err := downloadhistory.Command(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("download history unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "torrent-metadata" {
		if err := torrenttransfer.MetadataCommand(context.Background(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("torrent metadata unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "search-results" {
		if err := searchresults.Command(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("search results unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "filter-resources" {
		if err := filterconfig.ServeResources(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("resource filter unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "library-inventory" {
		if err := httpserver.LibraryInventoryCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("library inventory unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "tmdb-people" {
		if err := httpserver.TMDBPeopleCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("TMDB people unavailable")
			os.Exit(1)
		}
		return
	}
	if (len(os.Args) == 3 || len(os.Args) == 4) && os.Args[1] == "media-category" {
		template := os.Getenv("NASTOOL_DEFAULT_CATEGORY")
		if template == "" && len(os.Args) == 4 {
			template = os.Args[3]
		}
		if err := httpserver.MediaCategoryCommand(context.Background(), config.ApplicationPath(), template, os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("media category unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "notification-page" {
		if err := httpserver.NotificationPageCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("notification page operation unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "word-page" {
		if err := httpserver.WordPageCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("custom words unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "service-test" {
		if err := httpserver.ServiceTestCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Args[3], os.Stdin, os.Stdout); err != nil {
			slog.Error("service diagnostic unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "download-settings" {
		if err := httpserver.DownloadSettingsCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("download settings unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "filter-page" {
		if err := httpserver.FilterPageCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("filter page operation unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "stage-torrent" {
		if err := httpserver.TorrentUploadCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Args[3], os.Stdin, os.Stdout); err != nil {
			slog.Error("torrent upload unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "download-page" {
		if err := httpserver.DownloadPageCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("download page operation unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "download-progress" {
		if err := httpserver.DownloadProgressCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("download progress unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "fanart-images" {
		if err := httpserver.FanartImagesCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("artwork unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "person-credits" {
		if err := httpserver.PersonCreditsCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("person credits unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "tmdb-detail" {
		if err := httpserver.TMDBDetailCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("media details unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "save-subscription" {
		if err := httpserver.ResolvedSubscriptionCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("subscription write unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "resource-search-plan" {
		if err := httpserver.ResourceSearchPlanCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("resource search plan unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "parse-search-keyword" {
		if err := mediameta.SearchKeywordCommand(os.Stdin, os.Stdout); err != nil {
			slog.Error("invalid media search keyword")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "media-counts" {
		if err := mediaserver.MediaCountsCommand(context.Background(), os.Stdin, os.Stdout); err != nil {
			slog.Error("media counts unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "config-test" {
		if err := httpserver.ConfigurationTestCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("configuration test unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "search-titles" {
		if err := httpserver.SearchTitlesCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("media title search unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "render-notification" {
		if err := notificationtemplate.Command(os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "telegram-receiver" {
		if err := httpserver.TelegramReceiverCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("Telegram receiver unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "telegram-incoming" {
		if err := httpserver.TelegramIncomingCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Args[3], os.Stdin, os.Stdout); err != nil {
			slog.Error("Telegram callback unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "send-slack" {
		if err := httpserver.SendSlackCommand(context.Background(), os.Args[2], os.Stdin); err != nil {
			slog.Error("Slack delivery failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "send-telegram" {
		if err := httpserver.SendTelegramCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin); err != nil {
			slog.Error("Telegram notification failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "send-notification" {
		if err := httpserver.SendPushCommand(context.Background(), os.Args[2], os.Stdin); err != nil {
			slog.Error("notification delivery failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "send-wechat" {
		if err := httpserver.SendWeChatMessages(context.Background(), os.Stdin, os.Stdout); err != nil {
			slog.Error("WeChat delivery failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "send-synologychat" {
		if err := httpserver.SendSynologyCommand(context.Background(), os.Args[2], os.Stdin); err != nil {
			slog.Error("Synology Chat delivery failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "send-webhook" {
		if err := httpserver.SendWebhookCommand(context.Background(), os.Args[2], os.Stdin); err != nil {
			slog.Error("webhook notification failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "message-center" {
		if err := httpserver.MessageCenterCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("system message center unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "site-admission" {
		if err := httpserver.SiteAdmissionCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdout); err != nil {
			slog.Error("site admission unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "site-statistics-scheduler" {
		if err := httpserver.StatisticsSchedulerCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("site statistics scheduler unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "site-statistics-run" {
		if err := httpserver.StatisticsRunCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("site statistics refresh or notification unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "application-config" {
		if err := httpserver.ApplicationConfigCommand(config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("application configuration request failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "system-setting" {
		if err := httpserver.SystemSettingCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("system setting request failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "library-directory" {
		if err := httpserver.LibraryDirectoryCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("library directory request failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "system-diagnostics" {
		if err := httpserver.SystemDiagnosticsCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("system diagnostics unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "account-page" {
		if err := httpserver.AccountPageCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("account service unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "indexer-page" {
		if err := httpserver.IndexerPageCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Args[3], os.Stdin, os.Stdout); err != nil {
			slog.Error("indexer page operation unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "site-management" {
		if err := httpserver.SiteManagementCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Args[3], os.Stdin, os.Stdout); err != nil {
			slog.Error("site management unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "site-statistics-read" {
		if err := httpserver.StatisticsReadCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Args[3], os.Stdin, os.Stdout); err != nil {
			slog.Error("site statistics query unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "site-statistics" {
		if err := httpserver.ScheduledStatisticsCommand(context.Background(), config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("scheduled site statistics unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "render-catalog" {
		if err := httpserver.RenderCatalogCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("browser catalog search unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "catalog-resources" {
		if err := builtinindexer.CatalogPageCommand(context.Background(), os.Stdin, os.Stdout); err != nil {
			slog.Error("catalog resource page unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "mteam-rss-server" {
		if err := httpserver.RunMTeamRSS(config.ApplicationPath(), os.Stdin, os.Stdout); err != nil {
			slog.Error("M-Team RSS service could not run", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "mteam-statistics" {
		if err := sitestats.MTeamStatisticsCommand(context.Background(), os.Stdin, os.Stdout); err != nil {
			slog.Error("M-Team account statistics unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && (os.Args[1] == "indexer-worker" || os.Args[1] == "indexer-view" || os.Args[1] == "indexer-check") {
		if err := httpserver.IndexerHostCommand(config.ApplicationPath(), os.Args[2], os.Args[1], os.Stdin, os.Stdout); err != nil {
			slog.Error("indexer plugin runtime unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "installed-indexer" {
		if err := database.InstalledIndexerCommand(context.Background(), config.ApplicationPath(), os.Args[2], os.Args[3], os.Stdin, os.Stdout); err != nil {
			slog.Error("installed indexer unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "external-indexer" {
		if err := externalindexer.PluginCommand(context.Background(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("external indexer request failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "plugin-editors" {
		if err := database.PluginEditors(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			if errors.Is(err, database.ErrPluginConfigChanged) {
				os.Exit(3)
			}
			slog.Error("plugin editor data unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "plugin-market" {
		if err := database.PluginMarket(context.Background(), config.ApplicationPath(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			slog.Error("plugin market unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "mteam-profile" || os.Args[1] == "mteam-detail") {
		if err := builtinindexer.MTeamInspectCommand(context.Background(), os.Args[1], os.Stdin, os.Stdout); err != nil {
			slog.Error("M-Team site request failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "site-torrent" {
		if err := builtinindexer.SiteTorrentCommand(context.Background(), os.Stdin, os.Stdout); err != nil {
			slog.Error("site torrent unavailable")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "mteam-download" {
		if err := builtinindexer.MTeamDownloadCommand(context.Background(), os.Stdin, os.Stdout); err != nil {
			slog.Error("M-Team torrent download failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "torrentleech-resources" || os.Args[1] == "tnode-resources" || os.Args[1] == "mteam-resources") {
		if err := builtinindexer.ResourcePageCommand(context.Background(), os.Args[1], os.Stdin, os.Stdout); err != nil {
			slog.Error("site resource request failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "plugin-config" {
		if err := database.PluginConfig(context.Background(), config.ApplicationPath(), os.Args[2:], os.Stdin, os.Stdout); err != nil {
			if errors.Is(err, database.ErrPluginConfigChanged) {
				os.Exit(3)
			}
			slog.Error("plugin-config", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "plugin-installation" {
		if err := database.PluginInstallation(context.Background(), config.ApplicationPath(), os.Args[2:], os.Stdout); err != nil {
			slog.Error("plugin-installation", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "custom-hosts" {
		if err := httpserver.CustomHostsCommand(context.Background(), os.Args[2:], os.Stdin, os.Stdout); err != nil {
			slog.Error("custom-hosts", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "plugin-page" {
		if err := pluginpage.Convert(os.Stdin, os.Stdout); err != nil {
			slog.Error("plugin-page", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 {
		if (os.Args[1] == "init-db" || os.Args[1] == "--init-db" || os.Args[1] == "init-data") && len(os.Args) == 2 {
			command := os.Args[1]
			if command == "--init-db" {
				command = "init-db"
			}
			if err := withInstallationAssets(func() error { return dbinit.Run(config.ApplicationPath(), command) }); err != nil {
				slog.Error(os.Args[1], "error", err)
				os.Exit(1)
			}
			return
		}
		if os.Args[1] != "restore" {
			slog.Error("unknown command")
			os.Exit(2)
		}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		if err := restoreCommand(ctx, os.Args[2:], config.ApplicationPath(), os.Stdout); err != nil {
			slog.Error("backup restore", "error", err)
			os.Exit(1)
		}
		return
	}
	journal := runlog.New()
	closeLog, err := startServiceLog(config.ApplicationPath(), journal)
	if err != nil {
		slog.Error("cannot open desktop log", "error", err)
		os.Exit(1)
	}
	defer closeLog()
	shutdownSignal, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := runApplication(shutdownSignal, journal); err != nil {
		slog.Error("server lifecycle failed", "error", err)
		os.Exit(1)
	}
}

func holdApplication(cfg config.Config) (func(), error) {
	path := cfg.ApplicationConfigPath
	if path == "" {
		return nil, errors.New("set NASTOOL_CONFIG to the application configuration on the data host")
	}
	if cfg.DisableLegacy && os.Getenv("NASTOOL_CONFIG") != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
	}
	if !cfg.DisableLegacy {
		return backuprestore.HoldStartup(path)
	}
	return dbinit.HoldApplication(path)
}
