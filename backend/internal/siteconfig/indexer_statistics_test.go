package siteconfig

import (
	"path/filepath"
	"testing"
)

func TestIndexerStatisticsExistingRowsAndRounding(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.database.Exec(`INSERT INTO INDEXER_STATISTICS(INDEXER,RESULT,SECONDS) VALUES ('A','Y',2.25),('A','N',2.25),('A','?',NULL),('B','Y',NULL)`); err != nil {
		t.Fatal(err)
	}
	rows, err := s.IndexerStatistics(t.Context())
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	a := rows[0]
	if *a.Name != "A" || a.Total != 3 || a.Fail != 1 || a.Success != 1 || a.Average != 2.2 || rows[1].Average != 0 {
		t.Fatal(rows)
	}
}
