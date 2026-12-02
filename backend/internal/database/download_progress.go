package database

import (
	"context"

	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
)

// ReadProgressDownloader opens the existing database read-only, and releases
// the restore lock before the caller contacts the selected downloader.
func ReadProgressDownloader(ctx context.Context, path string, id int64) (downloaderconfig.Downloader, error) {
	db, closeDB, err := openPluginDatabase(path, true)
	if err != nil {
		return downloaderconfig.Downloader{}, err
	}
	defer closeDB()
	return downloaderconfig.GetIn(ctx, db, id)
}
