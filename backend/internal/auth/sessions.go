package auth

import (
	"context"
	"crypto/sha256"
	"time"
)

func (service *Service) generation(ctx context.Context, username string) (int64, error) {
	var generation int64
	err := service.users.database.QueryRowContext(ctx, "SELECT COALESCE((SELECT generation FROM GO_ACCOUNT_GENERATIONS WHERE name=?),0)", username).Scan(&generation)
	return generation, err
}

// Capture the generation before checking credentials. A concurrent deletion
// invalidates any session created from the old account, even across processes.
func (service *Service) Login(ctx context.Context, name, password string, lifetime time.Duration) (User, string, error) {
	generation, err := service.generation(ctx, name)
	if err != nil {
		return User{}, "", err
	}
	user, err := service.Authenticate(ctx, name, password)
	if err != nil {
		return User{}, "", err
	}
	service.mu.RLock()
	defer service.mu.RUnlock()
	token, err := service.tokens.issue(name, lifetime, generation)
	return user, token, err
}

func (service *Service) IssueToken(username string, lifetime time.Duration) (string, error) {
	generation, err := service.generation(context.Background(), username)
	if err != nil {
		return "", err
	}
	service.mu.RLock()
	defer service.mu.RUnlock()
	return service.tokens.issue(username, lifetime, generation)
}

func (service *Service) VerifyToken(token string) (Claims, error) {
	service.mu.RLock()
	claims, err := service.tokens.Verify(token)
	service.mu.RUnlock()
	if err != nil {
		return Claims{}, err
	}
	digest := sha256.Sum256([]byte(token))
	var valid bool
	err = service.users.database.QueryRow("SELECT COALESCE((SELECT generation FROM GO_ACCOUNT_GENERATIONS WHERE name=?),0)=? AND NOT EXISTS(SELECT 1 FROM GO_REVOKED_SESSIONS WHERE digest=?)", claims.Username, claims.Generation, digest[:]).Scan(&valid)
	if err != nil || !valid {
		return Claims{}, ErrInvalidToken
	}
	return claims, nil
}

func (service *Service) RevokeToken(token string) error {
	claims, err := service.VerifyToken(token)
	if err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(token))
	tx, err := service.users.database.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM GO_REVOKED_SESSIONS WHERE expires<=?", time.Now().Unix()); err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT OR IGNORE INTO GO_REVOKED_SESSIONS(digest,expires) VALUES (?,?)", digest[:], claims.Expires); err != nil {
		return err
	}
	return tx.Commit()
}
