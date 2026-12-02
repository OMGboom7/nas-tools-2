package transfercache

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestCacheSharedMarkersAndAtomicRemoval(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	path := filepath.Join(root, "config.yaml")
	db, err := sql.Open("sqlite", filepath.Join(root, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE SYNC_HISTORY(ID INTEGER PRIMARY KEY,PATH TEXT,SRC TEXT,DEST TEXT);
	CREATE TABLE TRANSFER_HISTORY(ID INTEGER PRIMARY KEY);
	CREATE TABLE TRANSFER_UNKNOWN(ID INTEGER PRIMARY KEY);
	INSERT INTO TRANSFER_HISTORY VALUES(12); INSERT INTO TRANSFER_UNKNOWN VALUES(9);`); err != nil {
		t.Fatal(err)
	}
	run := func(op, body, want string) {
		t.Helper()
		var out bytes.Buffer
		if err := Command(ctx, path, op, strings.NewReader(body), &out); err != nil || strings.TrimSpace(out.String()) != want {
			t.Fatal(op, err, out.String())
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := execute(ctx, path, "record", query{Path: "/源/A.mkv"})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var n int
	check := func(q string, want int) {
		t.Helper()
		if err := db.QueryRow(q).Scan(&n); err != nil || n != want {
			t.Fatal(q, n, err)
		}
	}
	check("SELECT COUNT(*) FROM TRANSFER_BLACKLIST", 1)
	run("contains", `{"paths":["/源/A.mkv","/else","/源/A.mkv"]}`, "[true,false,true]")
	run("record", `{"path":"/keep"}`, "true")
	for _, dest := range []string{"/library", "/library", "/second"} {
		run("sync-record", `{"path":"/源/A.mkv","source":"/源","dest":"`+dest+`"}`, "true")
	}
	check("SELECT COUNT(*) FROM SYNC_HISTORY", 2)
	run("sync-contains", `{"path":"/源/A.mkv","dest":"/second"}`, "true")
	run("remove", `{"path":"/源/A.mkv"}`, "true")
	check("SELECT COUNT(*) FROM SYNC_HISTORY", 0)
	check("SELECT COUNT(*) FROM TRANSFER_BLACKLIST WHERE PATH='/keep'", 1)
	run("sync-record", `{"path":"x","source":"s","dest":"d"}`, "true")
	if _, err := db.Exec(`CREATE TRIGGER prevent_delete BEFORE DELETE ON SYNC_HISTORY BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	if err := Clear(ctx, path); err == nil {
		t.Fatal("reported successful partial deletion")
	}
	check("SELECT COUNT(*) FROM TRANSFER_BLACKLIST", 1)
	if _, err := db.Exec("DROP TRIGGER prevent_delete"); err != nil {
		t.Fatal(err)
	}
	run("clear", "{}", "true")
	run("clear", "{}", "true")
	check("SELECT COUNT(*) FROM TRANSFER_HISTORY", 1)
	check("SELECT COUNT(*) FROM TRANSFER_UNKNOWN", 1)
	check("SELECT COUNT(*) FROM SYNC_HISTORY", 0)
	check("SELECT COUNT(*) FROM TRANSFER_BLACKLIST", 0)
	run("sync-record", `{"path":"x","source":"s","dest":"d"}`, "true")
	run("record", `{"path":"x"}`, "true")
	run("clear-history", "{}", "true")
	check("SELECT COUNT(*) FROM TRANSFER_HISTORY", 0)
	check("SELECT COUNT(*) FROM TRANSFER_BLACKLIST", 0)
	check("SELECT COUNT(*) FROM SYNC_HISTORY", 1)
	run("record", `{"path":"y"}`, "true")
	run("clear-history", "{}", "true")
	check("SELECT COUNT(*) FROM TRANSFER_BLACKLIST", 1)
}
