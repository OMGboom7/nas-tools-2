package database

import (
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func installedScriptFixture(t *testing.T) (*sql.DB, string, string, string) {
	t.Helper()
	dir, scripts := t.TempDir(), t.TempDir()
	path, cfg := filepath.Join(dir, "user.db"), filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, []byte("app: {init_files: [previous.sql]}\ncustom: keep\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := PrepareApplicationDatabases(dir); err != nil {
		t.Fatal(err)
	}
	// The standalone service creates history lazily on a new volume.
	db := userSchemaFixture(t, path, "DROP TABLE TRANSFER_HISTORY")
	t.Setenv("NASTOOL_INIT_SQL_DIR", scripts)
	return db, path, cfg, scripts
}

func writeInstalledSQL(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestInstalledSQLConcurrentStartsAndOldReceipts(t *testing.T) {
	db, path, cfg, dir := installedScriptFixture(t)
	writeInstalledSQL(t, dir, "previous.sql", "invalid previously applied SQL")
	writeInstalledSQL(t, dir, "init_filter.sql", "invalid replacement for an embedded preset")
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	writeInstalledSQL(t, filepath.Join(dir, "nested"), "ignored.sql", "invalid nested SQL")
	writeInstalledSQL(t, dir, "01-数据.SQL", "\ufeff"+`
		BEGIN IMMEDIATE;
		CREATE TABLE extras(id INTEGER PRIMARY KEY, content TEXT);
		CREATE TABLE log(content TEXT);
		CREATE TRIGGER added AFTER INSERT ON extras BEGIN
			INSERT INTO log VALUES(CASE WHEN NEW.id=1 THEN 'one;' ELSE 'two' END);
			INSERT INTO log VALUES(NEW.content);
		END;
		INSERT INTO extras VALUES(1,'semi;
colon'); INSERT INTO extras VALUES(2,'quote'';end');
		COMMIT;
		BEGIN;
		INSERT INTO extras VALUES(3,'rolled back');
		ROLLBACK;
		BEGIN DEFERRED TRANSACTION;
		SAVEPOINT checkpoint;
		INSERT INTO extras VALUES(4,'rolled back to checkpoint');
		ROLLBACK TRANSACTION TO SAVEPOINT checkpoint;
		RELEASE checkpoint;
		END;
	`)
	writeInstalledSQL(t, dir, "02.sql", `-- Full classic table exists on a new native volume.
		INSERT INTO TRANSFER_HISTORY(TITLE) SELECT content FROM extras WHERE id=2`)
	results := make(chan error, 3)
	for range cap(results) {
		go func() { results <- InitializeUserData(path, cfg) }()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	requireSchemaValue(t, db, "SELECT count(*) FROM extras", "2")
	requireSchemaValue(t, db, "SELECT count(*) FROM log", "4")
	requireSchemaValue(t, db, "SELECT content FROM extras WHERE id=1", "semi;\ncolon")
	requireSchemaValue(t, db, "SELECT TITLE FROM TRANSFER_HISTORY", "quote';end")
	files, err := config.NewStore(cfg).SyncInitializationFiles()
	want := append([]string{"previous.sql"}, initialScripts...)
	want = append(want, "01-数据.SQL", "02.sql")
	if err != nil || !slices.Equal(files, want) {
		t.Fatal(files, err)
	}
}

func TestInstalledSQLRollsBackAndRetries(t *testing.T) {
	db, path, cfg, dir := installedScriptFixture(t)
	writeInstalledSQL(t, dir, "01.sql", "CREATE TABLE attempt(value INTEGER); SAVEPOINT dangling;")
	for _, invalid := range []string{
		"BEGIN; INSERT INTO attempt VALUES(1); COMMIT; INSERT INTO missing VALUES(2)",
		"INSERT INTO attempt VALUES(1); ; /* comment */ -- comment\n COMMIT; INSERT INTO missing VALUES(2)",
		"BEGIN; INSERT INTO attempt VALUES(1)",
		"ROLLBACK TO dangling;",
		"INSERT INTO attempt VALUES(1);\x00unexpected",
	} {
		writeInstalledSQL(t, dir, "02.sql", invalid)
		if err := InitializeUserData(path, cfg); err == nil || !strings.Contains(err.Error(), "02.sql") {
			t.Fatalf("bad script: %v", err)
		}
		requireSchemaValue(t, db, "SELECT count(*) FROM sqlite_master WHERE name='attempt'", "0")
		files, err := config.NewStore(cfg).SyncInitializationFiles()
		if err != nil || slices.Contains(files, "02.sql") || slices.Contains(files, "01.sql") {
			t.Fatal(files, err)
		}
	}
	writeInstalledSQL(t, dir, "02.sql", "INSERT INTO attempt VALUES(42);")
	if err := InitializeUserData(path, cfg); err != nil {
		t.Fatal(err)
	}
	requireSchemaValue(t, db, "SELECT sum(value) FROM attempt", "42")
}

func TestInstalledSQLRepairsConfigAfterPackageChanges(t *testing.T) {
	db, path, cfg, dir := installedScriptFixture(t)
	writeInstalledSQL(t, dir, "extra.sql", "CREATE TABLE retained(id); INSERT INTO retained VALUES(1);")
	if err := os.Mkdir(cfg+".bak", 0700); err != nil {
		t.Fatal(err)
	}
	if err := InitializeUserData(path, cfg); err == nil || !strings.Contains(err.Error(), "record completed scripts") {
		t.Fatalf("mirror: %v", err)
	}
	requireSchemaValue(t, db, "SELECT count(*) FROM retained", "1")
	if err := os.Rename(cfg+".bak", cfg+".obstruction"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NASTOOL_INIT_SQL_DIR", "")
	if err := InitializeUserData(path, cfg); err != nil {
		t.Fatal(err)
	}
	files, err := config.NewStore(cfg).SyncInitializationFiles()
	if err != nil || !slices.Contains(files, "extra.sql") {
		t.Fatal(files, err)
	}
	requireSchemaValue(t, db, "SELECT count(*) FROM retained", "1")
}
