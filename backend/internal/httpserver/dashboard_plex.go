package httpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sync"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/mediaserver"
)

// One server process shares discovery between counts, the catalog, media lists and artwork.
// A configuration change invalidates the cached server and its resource token.
type dashboardPlexSession struct {
	mu          sync.Mutex
	fingerprint [32]byte
	expires     time.Time
	client      *mediaserver.Client
	err         error
}

func (session *dashboardPlexSession) connect(ctx context.Context, settings map[string]any, transport http.RoundTripper) (*mediaserver.Client, error) {
	user, password, name := text(settings["username"]), text(settings["password"]), text(settings["servername"])
	identity := sha256.Sum256([]byte("nas-tools/library-dashboard\x00" + user + "\x00" + name))
	fingerprint := sha256.Sum256([]byte(user + "\x00" + name + "\x00" + password))
	session.mu.Lock()
	defer session.mu.Unlock()
	if fingerprint == session.fingerprint && time.Now().Before(session.expires) {
		return session.client, session.err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client, err := mediaserver.ResolvePlexAccount(ctx, user, password, name, hex.EncodeToString(identity[:16]), false, transport)
	if ctx.Err() == nil {
		session.fingerprint = fingerprint
		session.client, session.err = client, err
		session.expires = time.Now().Add(time.Hour)
		if err != nil {
			session.expires = time.Now().Add(time.Minute)
		}
	}
	return client, err
}

func dashboardPlexAccount(kind string, settings map[string]any) bool {
	return kind == "plex" && (text(settings["host"]) == "" || text(settings["token"]) == "") && plexAccountConfigured(settings)
}

func (s dashboardService) mediaClient(ctx context.Context, snapshot map[string]any) (*mediaserver.Client, string, map[string]any, error) {
	kind, settings := mediaSettings(snapshot)
	if dashboardPlexAccount(kind, settings) {
		c, err := s.plex.connect(ctx, settings, s.client.Transport)
		return c, kind, settings, err
	}
	return configuredMediaClient(snapshot, s.client.Transport)
}
