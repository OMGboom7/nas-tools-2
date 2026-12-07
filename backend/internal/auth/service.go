package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"unicode"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

var (
	ErrInvalidCredentials     = errors.New("invalid username or password")
	ErrInvalidUser            = errors.New("invalid user data")
	ErrAdministratorImmutable = errors.New("administrator account is configured in config.yaml")
)

var administratorPermissions = []string{
	"我的媒体库", "资源搜索", "探索", "站点管理", "订阅管理",
	"下载管理", "媒体整理", "服务", "插件", "系统设置",
}

type Service struct {
	configMu    sync.Mutex
	configPath  string
	configFile  os.FileInfo
	mu          sync.RWMutex
	application config.Application
	users       *SQLiteUserStore
	tokens      *TokenManager
}

func NewService(application config.Application) (*Service, error) {
	tokens, err := NewTokenManager(application.Security.APIKey)
	if err != nil {
		return nil, err
	}
	service := &Service{application: application, tokens: tokens}
	store, err := OpenSQLiteUserStore(application.UserDatabasePath())
	if err != nil {
		return nil, err
	}
	service.users = store
	return service, nil
}

// A long-lived server also observes saves from the local configuration CLI.
func (service *Service) WatchConfiguration(path string) { service.configPath = path }

func (service *Service) RefreshConfiguration() error {
	if service.configPath == "" {
		return nil
	}
	service.configMu.Lock()
	defer service.configMu.Unlock()
	info, err := os.Stat(service.configPath)
	if err != nil {
		return err
	}
	last := service.configFile
	if last != nil && os.SameFile(last, info) && last.ModTime() == info.ModTime() && last.Size() == info.Size() {
		return nil
	}
	app, err := config.LoadApplication(service.configPath)
	if err != nil {
		return err
	}
	if err := service.ReloadApplication(app); err != nil {
		return err
	}
	service.configFile = info
	return nil
}

func (service *Service) ReloadApplication(application config.Application) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	if application.Security.APIKey != service.application.Security.APIKey {
		tokens, err := NewTokenManager(application.Security.APIKey)
		if err != nil {
			return err
		}
		service.tokens = tokens
	}
	service.application = application
	return nil
}

func (service *Service) Authenticate(ctx context.Context, username, password string) (User, error) {
	if err := service.RefreshConfiguration(); err != nil {
		return User{}, ErrInvalidCredentials
	}
	if username == "" || len(username) > 128 || password == "" || len(password) > 1024 {
		return User{}, ErrInvalidCredentials
	}
	service.mu.RLock()
	adminUser := service.application.App.LoginUser
	adminPassword := service.application.App.LoginPassword
	service.mu.RUnlock()
	if username == adminUser {
		if !VerifyPassword(adminPassword, password) {
			return User{}, ErrInvalidCredentials
		}
		return User{ID: 0, Name: username, Permissions: append([]string(nil), administratorPermissions...)}, nil
	}
	user, err := service.users.FindByName(ctx, username)
	if err != nil || user.ID <= 0 || !VerifyPassword(user.Password, password) {
		return User{}, ErrInvalidCredentials
	}
	if NeedsPasswordRehash(user.Password) {
		if upgraded, hashErr := HashPassword(password); hashErr == nil {
			_ = service.users.UpdatePassword(ctx, user.ID, upgraded)
		}
	}
	return user, nil
}

func (service *Service) FindUser(ctx context.Context, username string) (User, error) {
	service.mu.RLock()
	adminUser := service.application.App.LoginUser
	service.mu.RUnlock()
	if username == adminUser {
		return User{ID: 0, Name: username, Permissions: append([]string(nil), administratorPermissions...)}, nil
	}
	user, err := service.users.FindByName(ctx, username)
	if err == nil && user.ID <= 0 {
		return User{}, ErrUserNotFound
	}
	return user, err
}

func (service *Service) ListUsers(ctx context.Context) ([]User, error) {
	users, err := service.users.List(ctx)
	if err != nil {
		return nil, err
	}
	list := users[:0]
	for _, user := range users {
		if user.ID > 0 && !service.IsAdministrator(user.Name) {
			list = append(list, user)
		}
	}
	return list, nil
}

func (service *Service) CreateUser(ctx context.Context, username, password string, permissions []string) (User, error) {
	username = strings.TrimSpace(username)
	if !validUsername(username) || len(password) < 8 || len(password) > 1024 {
		return User{}, ErrInvalidUser
	}
	if service.IsAdministrator(username) {
		return User{}, ErrUserExists
	}
	permissions, err := normalizePermissions(permissions)
	if err != nil {
		return User{}, err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return User{}, fmt.Errorf("hash new user password: %w", err)
	}
	return service.users.Create(ctx, User{Name: username, Password: hash, Permissions: permissions})
}

func (service *Service) DeleteUser(ctx context.Context, username string) error {
	return service.DeleteCurrentUser(ctx, username, 0)
}

func (service *Service) DeleteCurrentUser(ctx context.Context, username string, expectedID int64) error {
	username = strings.TrimSpace(username)
	if service.IsAdministrator(username) {
		return ErrAdministratorImmutable
	}
	if !validUsername(username) {
		return ErrInvalidUser
	}
	return service.users.deleteAccount(ctx, username, expectedID)
}

func (service *Service) IsAdministrator(username string) bool {
	service.mu.RLock()
	defer service.mu.RUnlock()
	return username == service.application.App.LoginUser
}

func validUsername(username string) bool {
	if username == "" || len(username) > 128 {
		return false
	}
	for _, character := range username {
		if unicode.IsControl(character) || unicode.IsSpace(character) {
			return false
		}
	}
	return true
}

func normalizePermissions(values []string) ([]string, error) {
	allowed := make(map[string]bool, len(administratorPermissions))
	for _, permission := range administratorPermissions {
		allowed[permission] = true
	}
	seen := make(map[string]bool, len(values))
	permissions := make([]string, 0, len(values))
	for _, value := range values {
		permission := strings.TrimSpace(value)
		if permission == "" || seen[permission] {
			continue
		}
		if !allowed[permission] {
			return nil, ErrInvalidUser
		}
		seen[permission] = true
		permissions = append(permissions, permission)
	}
	return permissions, nil
}

func (service *Service) FindUserByID(ctx context.Context, id int64) (User, error) {
	if id == 0 {
		service.mu.RLock()
		defer service.mu.RUnlock()
		return User{ID: 0, Name: service.application.App.LoginUser, Permissions: TopMenus()}, nil
	}
	user, err := scanUser(service.users.database.QueryRowContext(ctx,
		"SELECT ID, NAME, PASSWORD, COALESCE(PRIS, '') FROM CONFIG_USERS WHERE ID=?", id))
	if err == nil && service.IsAdministrator(user.Name) {
		return User{}, ErrUserNotFound
	}
	return user, err
}

func (service *Service) Close() error { return service.users.Close() }
