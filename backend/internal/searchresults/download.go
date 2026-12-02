package searchresults

import (
	"context"
	"database/sql"
	"encoding/json"
)

// Source records requirements observed by the indexer alongside a saved ID.
// Older result rows have only the classic fields, including their enclosure.
type Source struct {
	IndexerID       string
	MinimumSeedTime *int64
	MinimumRatio    *float64
	HitAndRun       *bool
}

type DownloadItem struct {
	Title, Description, Site, PageURL, Enclosure, Size string
	UploadFactor, DownloadFactor                       *float64
	Source                                             Source
}

func DownloadByID(ctx context.Context, path string, id int64) (DownloadItem, error) {
	var item DownloadItem
	err := withResultsDB(ctx, path, "ro", func(ctx context.Context, db *sql.DB) error {
		tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return err
		}
		defer tx.Rollback()
		err = tx.QueryRowContext(ctx, `SELECT COALESCE(TORRENT_NAME,''),COALESCE(DESCRIPTION,''),COALESCE(SITE,''),COALESCE(PAGEURL,''),COALESCE(ENCLOSURE,''),COALESCE(SIZE,''),UPLOAD_VOLUME_FACTOR,DOWNLOAD_VOLUME_FACTOR FROM SEARCH_RESULT_INFO WHERE ID=?`, id).Scan(&item.Title, &item.Description, &item.Site, &item.PageURL, &item.Enclosure, &item.Size, &item.UploadFactor, &item.DownloadFactor)
		if err != nil {
			return err
		}
		var exists bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='GO_SEARCH_RESULT_SOURCE' AND type='table')`).Scan(&exists); err != nil || !exists {
			return err
		}
		var doc string
		err = tx.QueryRowContext(ctx, `SELECT DOCUMENT FROM GO_SEARCH_RESULT_SOURCE WHERE ID=?`, id).Scan(&doc)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(doc), &item.Source)
	})
	return item, err
}

// SourcesByEnclosure finds the requirements saved under every current ID for
// this URL, including when a client posts the link instead of its numeric ID.
func SourcesByEnclosure(ctx context.Context, path, link string) ([]Source, error) {
	var sources []Source
	err := withResultsDB(ctx, path, "ro", func(ctx context.Context, db *sql.DB) error {
		var exists bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='GO_SEARCH_RESULT_SOURCE' AND type='table')").Scan(&exists); err != nil || !exists {
			return err
		}
		rows, err := db.QueryContext(ctx, "SELECT s.DOCUMENT FROM SEARCH_RESULT_INFO r JOIN GO_SEARCH_RESULT_SOURCE s ON s.ID=r.ID WHERE r.ENCLOSURE=? ORDER BY r.ID", link)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var doc string
			var s Source
			if err := rows.Scan(&doc); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(doc), &s); err != nil {
				return err
			}
			sources = append(sources, s)
		}
		return rows.Err()
	})
	return sources, err
}

func (i DownloadItem) Promotion() string {
	if i.UploadFactor == nil || i.DownloadFactor == nil {
		return "未知"
	}
	return describePromotion(storedFactor(*i.UploadFactor), storedFactor(*i.DownloadFactor)).Name
}
