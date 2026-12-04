package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

var (
	ErrUserNotFound = errors.New("user not found")
	ErrUserExists   = errors.New("user already exists")
)

type User struct {
	ID          int64
	Name        string
	Password    string
	Permissions []string
}

type SQLiteUserStore struct {
	database *sql.DB
}

func OpenSQLiteUserStore(path string) (*SQLiteUserStore, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create user database directory: %w", err)
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=rwc"}).String()
	database, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open user database: %w", err)
	}
	database.SetMaxOpenConns(1)
	if _, err := database.Exec("PRAGMA busy_timeout = 5000"); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("configure user database: %w", err)
	}
	if _, err := database.Exec("CREATE TABLE IF NOT EXISTS CONFIG_USERS (ID INTEGER PRIMARY KEY AUTOINCREMENT, NAME TEXT NOT NULL, PASSWORD TEXT NOT NULL, PRIS TEXT)"); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("initialize user database: %w", err)
	}
	for _, statement := range []string{
		"CREATE TABLE IF NOT EXISTS GO_ACCOUNT_GENERATIONS (name TEXT PRIMARY KEY, generation INTEGER NOT NULL, last_id INTEGER NOT NULL)",
		"CREATE TABLE IF NOT EXISTS GO_REVOKED_SESSIONS (digest BLOB PRIMARY KEY, expires INTEGER NOT NULL)",
	} {
		if _, err := database.Exec(statement); err != nil {
			database.Close()
			return nil, err
		}
	}
	return &SQLiteUserStore{database: database}, nil
}

func (store *SQLiteUserStore) List(ctx context.Context) ([]User, error) {
	rows, err := store.database.QueryContext(ctx,
		"SELECT ID, NAME, PASSWORD, COALESCE(PRIS, '') FROM CONFIG_USERS ORDER BY ID")
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	users := make([]User, 0)
	for rows.Next() {
		var user User
		var permissions string
		if err := rows.Scan(&user.ID, &user.Name, &user.Password, &permissions); err != nil {
			return nil, fmt.Errorf("scan user: %w", err)
		}
		user.Permissions = splitPermissions(permissions)
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	return users, nil
}

func (store *SQLiteUserStore) Create(ctx context.Context, user User) (User, error) {
	transaction, err := store.database.BeginTx(ctx, nil)
	if err != nil {
		return User{}, fmt.Errorf("begin create user: %w", err)
	}
	defer transaction.Rollback()
	var count int
	if err := transaction.QueryRowContext(ctx, "SELECT COUNT(1) FROM CONFIG_USERS WHERE NAME = ?", user.Name).Scan(&count); err != nil {
		return User{}, fmt.Errorf("check existing user: %w", err)
	}
	if count != 0 {
		return User{}, ErrUserExists
	}
	result, err := transaction.ExecContext(ctx,
		"INSERT INTO CONFIG_USERS (NAME, PASSWORD, PRIS) VALUES (?, ?, ?)",
		user.Name, user.Password, strings.Join(user.Permissions, ","))
	if err != nil {
		return User{}, fmt.Errorf("insert user: %w", err)
	}
	user.ID, err = result.LastInsertId()
	if err != nil {
		return User{}, fmt.Errorf("read inserted user ID: %w", err)
	}
	// Legacy SQLAlchemy databases can reuse the largest deleted rowid.
	// Keep the numeric identity stored in Flask sessions tied to one account.
	var retired int64
	if err := transaction.QueryRowContext(ctx, "SELECT COALESCE(MAX(last_id),0) FROM GO_ACCOUNT_GENERATIONS").Scan(&retired); err != nil {
		return User{}, err
	}
	if user.ID <= retired {
		if retired == math.MaxInt64 {
			return User{}, errors.New("account IDs exhausted")
		}
		if _, err := transaction.ExecContext(ctx, "UPDATE CONFIG_USERS SET ID=? WHERE ID=?", retired+1, user.ID); err != nil {
			return User{}, err
		}
		user.ID = retired + 1
	}
	if err := transaction.Commit(); err != nil {
		return User{}, fmt.Errorf("commit create user: %w", err)
	}
	return user, nil
}

func (store *SQLiteUserStore) Delete(ctx context.Context, name string) error {
	return store.deleteAccount(ctx, name, 0)
}

func (store *SQLiteUserStore) deleteAccount(ctx context.Context, name string, expectedID int64) error {
	tx, err := store.database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var retired int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(ID),0) FROM CONFIG_USERS WHERE NAME=? AND (?=0 OR ID=?)", name, expectedID, expectedID).Scan(&retired); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM CONFIG_USERS WHERE NAME = ? AND (?=0 OR ID=?)", name, expectedID, expectedID)
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read deleted user count: %w", err)
	}
	if count == 0 {
		return ErrUserNotFound
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO GO_ACCOUNT_GENERATIONS (name,generation,last_id) VALUES (?,1,?) ON CONFLICT(name) DO UPDATE SET generation=generation+1,last_id=MAX(last_id,excluded.last_id)", name, retired); err != nil {
		return err
	}
	return tx.Commit()
}

func (store *SQLiteUserStore) UpdatePassword(ctx context.Context, id int64, password string) error {
	_, err := store.database.ExecContext(ctx, "UPDATE CONFIG_USERS SET PASSWORD = ? WHERE ID = ?", password, id)
	if err != nil {
		return fmt.Errorf("upgrade user password: %w", err)
	}
	return nil
}

func (store *SQLiteUserStore) FindByName(ctx context.Context, name string) (User, error) {
	return scanUser(store.database.QueryRowContext(ctx,
		"SELECT ID, NAME, PASSWORD, COALESCE(PRIS, '') FROM CONFIG_USERS WHERE NAME = ? ORDER BY ID LIMIT 1", name))
}

func scanUser(row *sql.Row) (User, error) {
	var user User
	var permissions string
	err := row.Scan(&user.ID, &user.Name, &user.Password, &permissions)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrUserNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("query user: %w", err)
	}
	user.Permissions = splitPermissions(permissions)
	return user, nil
}

func (store *SQLiteUserStore) Close() error {
	return store.database.Close()
}

func splitPermissions(value string) []string {
	parts := strings.Split(value, ",")
	permissions := make([]string, 0, len(parts))
	for _, part := range parts {
		if permission := strings.TrimSpace(part); permission != "" {
			permissions = append(permissions, permission)
		}
	}
	return permissions
}
