package database

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"modernc.org/libc"
	sqlite "modernc.org/sqlite/lib"
)

// Only a directory selected by the installation is searched, never the
// configuration volume or the working directory. Built-ins have Go equivalents.
func runInstalledScripts(tx *sql.Tx, dir string, previous []string) ([]string, error) {
	if dir != "" {
		if !filepath.IsAbs(dir) {
			return nil, errors.New("NASTOOL_INIT_SQL_DIR must be absolute")
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		files, err := fs.ReadDir(root.FS(), ".")
		if err != nil {
			return nil, err
		}
		prepared := false
		for _, file := range files {
			name := file.Name()
			if !strings.EqualFold(filepath.Ext(name), ".sql") || slices.Contains(initialScripts, name) || file.IsDir() {
				continue
			}
			var recorded bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM GO_INITIAL_DATA_SCRIPTS WHERE NAME=?)", name).Scan(&recorded); err != nil {
				return nil, err
			}
			if recorded {
				continue
			}
			info, err := root.Stat(name)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if !slices.Contains(previous, name) {
				// On a standalone start some legacy tables are normally created
				// lazily. Installed SQL has always had the full user schema.
				if !prepared {
					if err := prepareTables(tx, userTables, true); err != nil {
						return nil, err
					}
					prepared = true
				}
				body, err := fs.ReadFile(root.FS(), name)
				if err != nil {
					return nil, err
				}
				if !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
					return nil, fmt.Errorf("%s: expected UTF-8 SQL without NUL bytes", name)
				}
				if err := execInstalledSQL(tx, string(body)); err != nil {
					return nil, fmt.Errorf("initialize %s: %w", name, err)
				}
			}
			res, err := tx.Exec("INSERT INTO GO_INITIAL_DATA_SCRIPTS(NAME,SOURCE) VALUES(?,'installation')", name)
			if err != nil {
				return nil, err
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return nil, fmt.Errorf("cannot record completion of %s", name)
			}
		}
	}
	// Repair a YAML write interrupted after the database commit, even if the
	// newer installation no longer ships that script.
	rows, err := tx.Query("SELECT NAME FROM GO_INITIAL_DATA_SCRIPTS WHERE SOURCE='installation' ORDER BY NAME")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var missing []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if !slices.Contains(previous, name) {
			missing = append(missing, name)
		}
	}
	return missing, rows.Err()
}

func skipSQLTrivia(s string) string {
	for {
		s = strings.TrimLeft(s, "; \t\r\n\v\f\ufeff")
		switch {
		case strings.HasPrefix(s, "--"):
			_, s, _ = strings.Cut(s, "\n")
		case strings.HasPrefix(s, "/*"):
			_, s, _ = strings.Cut(s[2:], "*/")
		default:
			return s
		}
	}
}

func initialSQLWord(s string) (string, string) {
	s = skipSQLTrivia(s)
	n := 0
	for n < len(s) && (s[n] >= 'A' && s[n] <= 'Z' || s[n] >= 'a' && s[n] <= 'z') {
		n++
	}
	return strings.ToUpper(s[:n]), s[n:]
}

// Ask SQLite for statement boundaries so semicolons in literals, comments,
// and trigger bodies keep their native meaning.
func execInstalledSQL(tx *sql.Tx, script string) error {
	tls := libc.NewTLS()
	defer tls.Close()
	// A script may leave its own savepoints open. Release them before
	// recording completion so a later file cannot roll back this file.
	id, err := uuid.NewRandom()
	if err != nil {
		return err
	}
	filePoint := "file_" + strings.ReplaceAll(id.String(), "-", "")
	if _, err := tx.Exec("SAVEPOINT " + filePoint); err != nil {
		return err
	}
	var block string
	for script = skipSQLTrivia(script); script != ""; script = skipSQLTrivia(script) {
		end := 0
		for {
			i := strings.IndexByte(script[end:], ';')
			if i < 0 {
				end = len(script)
				break
			}
			end += i + 1
			ptr, err := libc.CString(script[:end])
			if err != nil {
				return err
			}
			complete := sqlite.Xsqlite3_complete(tls, ptr)
			libc.Xfree(tls, ptr)
			if complete != 0 {
				break
			}
		}
		stmt := script[:end]
		script = script[end:]
		word, tail := initialSQLWord(stmt)
		switch word {
		case "BEGIN", "END", "COMMIT", "ROLLBACK":
			// Validate the original SQL before translating transaction blocks
			// into savepoints inside the initialization/receipt transaction.
			if _, err := tx.Exec("EXPLAIN " + stmt); err != nil {
				return err
			}
			if word == "ROLLBACK" {
				next, rest := initialSQLWord(tail)
				if next == "TRANSACTION" {
					next, _ = initialSQLWord(rest)
				}
				if next == "TO" {
					break
				}
			}
			if word == "BEGIN" {
				if block != "" {
					return errors.New("nested BEGIN in initialization script")
				}
				block = "block_" + filePoint
				stmt = "SAVEPOINT " + block
			} else {
				if block == "" {
					return errors.New("initialization script tried to end the enclosing transaction")
				}
				stmt = "RELEASE " + block
				if word == "ROLLBACK" {
					stmt = "ROLLBACK TO " + block + "; " + stmt
				}
				block = ""
			}
		}
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	if block != "" {
		return errors.New("unterminated initialization transaction")
	}
	_, err = tx.Exec("RELEASE " + filePoint)
	return err
}
