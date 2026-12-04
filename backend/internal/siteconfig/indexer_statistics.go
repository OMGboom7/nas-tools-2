package siteconfig

import (
	"context"
	"strconv"
	"time"
)

type IndexerStatistic struct {
	Name    *string `json:"name"`
	Total   int64   `json:"total"`
	Fail    int64   `json:"fail"`
	Success int64   `json:"success"`
	Average float64 `json:"avg"`
}

func (store *Store) IndexerStatistics(ctx context.Context) ([]IndexerStatistic, error) {
	rows, err := store.database.QueryContext(ctx, `SELECT INDEXER,COUNT(ID),
		SUM(CASE WHEN RESULT='N' THEN 1 ELSE 0 END),
		SUM(CASE WHEN RESULT='Y' THEN 1 ELSE 0 END),COALESCE(AVG(SECONDS),0)
		FROM INDEXER_STATISTICS GROUP BY INDEXER ORDER BY INDEXER`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []IndexerStatistic{}
	for rows.Next() {
		var item IndexerStatistic
		if err := rows.Scan(&item.Name, &item.Total, &item.Fail, &item.Success, &item.Average); err != nil {
			return nil, err
		}
		// Match the classic page's round-to-nearest one decimal place.
		item.Average, err = strconv.ParseFloat(strconv.FormatFloat(item.Average, 'f', 1, 64), 64)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (store *Store) RecordIndexer(ctx context.Context, name, kind, result string, seconds float64) error {
	_, err := store.database.ExecContext(ctx, `INSERT INTO INDEXER_STATISTICS(INDEXER,TYPE,SECONDS,RESULT,DATE) VALUES(?,?,?,?,?)`, name, kind, seconds, result, time.Now().Format(time.DateTime))
	return err
}
