package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"github.com/0xforee/nas-tools/backend/internal/runlog"
)

type Config struct {
	RunLog                *runlog.Buffer
	Address               string
	FrontendDist          string
	ApplicationConfigPath string
	SiteCatalogPath       string
	DefaultCategoryPath   string
	DisableLegacy         bool
	ManagedBrush          bool
	ManagedDiskSpace      bool
	ManagedMediaArchive   bool
	ManagedMTeamFeed      bool
	ManagedIndexerPlugins bool
	HostsPath             string
	RcloneConfigFile      string
	RcloneBinary          string
	MinioConfigFile       string
	MinioCAFile           string
	BrowserBinary         string
}

func FromEnv() (Config, error) {
	legacyURL := os.Getenv("NASTOOL_LEGACY_URL")
	native := legacyURL == ""
	switch os.Getenv("NASTOOL_DISABLE_LEGACY") {
	case "":
	case "true":
		native = true
	case "false":
		native = false
	default:
		return Config{}, fmt.Errorf("NASTOOL_DISABLE_LEGACY must be true or false")
	}
	// Existing paired deployments use this setting to select worker ownership.
	// API requests are always handled locally.
	if !native && legacyURL != "" {
		if _, err := url.ParseRequestURI(legacyURL); err != nil {
			return Config{}, fmt.Errorf("invalid NASTOOL_LEGACY_URL: %w", err)
		}
	}
	cfg := Config{
		Address:               os.Getenv("NASTOOL_GO_ADDRESS"),
		FrontendDist:          os.Getenv("NASTOOL_FRONTEND_DIST"),
		ApplicationConfigPath: ApplicationPath(),
		SiteCatalogPath:       os.Getenv("NASTOOL_SITE_CATALOG"),
		DefaultCategoryPath:   os.Getenv("NASTOOL_DEFAULT_CATEGORY"),
		DisableLegacy:         native,
		ManagedBrush:          os.Getenv("NASTOOL_BRUSH_MAINTENANCE_OWNER") == "go",
		ManagedDiskSpace:      os.Getenv("NASTOOL_DISK_SPACE_OWNER") == "go",
		ManagedMediaArchive:   os.Getenv("NASTOOL_MEDIA_ARCHIVE_OWNER") == "go",
		ManagedMTeamFeed:      os.Getenv("NASTOOL_MTEAM_RSS_OWNER") == "go",
		ManagedIndexerPlugins: os.Getenv("NASTOOL_INDEXER_PLUGINS_OWNER") == "go",
		HostsPath:             os.Getenv("NASTOOL_GO_HOSTS_PATH"),
		RcloneConfigFile:      os.Getenv("NASTOOL_RCLONE_CONFIG"),
		RcloneBinary:          envOrDefault("NASTOOL_RCLONE_BINARY", "rclone"),
		MinioConfigFile:       os.Getenv("NASTOOL_MINIO_CONFIG"),
		MinioCAFile:           os.Getenv("NASTOOL_MINIO_CA"),
		BrowserBinary:         envOrDefault("NASTOOL_BROWSER_BINARY", "auto"),
	}
	if cfg.HostsPath != "" && (!filepath.IsAbs(cfg.HostsPath) || !cfg.DisableLegacy) {
		return Config{}, fmt.Errorf("NASTOOL_GO_HOSTS_PATH requires an absolute path and NASTOOL_DISABLE_LEGACY=true")
	}
	if cfg.RcloneConfigFile != "" && (!filepath.IsAbs(cfg.RcloneConfigFile) || !cfg.DisableLegacy) {
		return Config{}, fmt.Errorf("NASTOOL_RCLONE_CONFIG requires an absolute path and NASTOOL_DISABLE_LEGACY=true")
	}
	if cfg.MinioConfigFile != "" && (!filepath.IsAbs(cfg.MinioConfigFile) || !cfg.DisableLegacy) || cfg.MinioCAFile != "" && (!filepath.IsAbs(cfg.MinioCAFile) || cfg.MinioConfigFile == "" || !cfg.DisableLegacy) {
		return Config{}, fmt.Errorf("NASTOOL_MINIO_CONFIG and optional NASTOOL_MINIO_CA require absolute paths and NASTOOL_DISABLE_LEGACY=true")
	}

	return cfg, nil
}

func ApplicationPath() string {
	return envOrDefault("NASTOOL_CONFIG", "/config/config.yaml")
}

func envOrDefault(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
