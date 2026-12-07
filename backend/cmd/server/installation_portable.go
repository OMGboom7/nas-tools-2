//go:build portable

package main

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
)

// package/build-standalone.sh stages the release assets alongside this file.
//
//go:embed all:releaseassets
var releaseFiles embed.FS

func configureInstallation() error {
	if os.Getenv("NASTOOL_CONFIG") == "" {
		path, err := executablePath()
		if err != nil {
			return err
		}
		if err := os.Setenv("NASTOOL_CONFIG", filepath.Join(filepath.Dir(path), "config", "config.yaml")); err != nil {
			return err
		}
	}
	return os.Setenv("NASTOOL_DISABLE_LEGACY", "true")
}

// Each process gets a private copy. Only configuration and databases persist
// beside the executable. A graceful restart releases assets before re-exec.
func withInstallationAssets(run func() error) error {
	dir, err := os.MkdirTemp("", "nas-tools-release-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	assets, err := fs.Sub(releaseFiles, "releaseassets")
	if err != nil {
		return err
	}
	if err := os.CopyFS(dir, assets); err != nil {
		return err
	}
	for key, relative := range map[string]string{
		"NASTOOL_FRONTEND_DIST":    "frontend",
		"NASTOOL_SITE_CATALOG":     "user.sites.bin",
		"NASTOOL_DEFAULT_CATEGORY": "default-category.yaml",
		"NASTOOL_INIT_SQL_DIR":     "sqls",
	} {
		if os.Getenv(key) == "" {
			if err := os.Setenv(key, filepath.Join(dir, relative)); err != nil {
				return err
			}
			defer os.Unsetenv(key)
		}
	}
	return run()
}
