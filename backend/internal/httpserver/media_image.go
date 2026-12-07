package httpserver

import (
	"context"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

const maxMediaImageSize = 12 << 20

type mediaImageProxy struct {
	classicCache   *classicImageCache
	publicImages   http.RoundTripper
	artworkCookies cipher.AEAD
	classic        bool
	plex           dashboardPlexSession
	secret         []byte
	client         *http.Client
	config         *config.Store
}

func (proxy *mediaImageProxy) rewriteProtected(kind, raw string) string {
	return proxy.protectedArtwork(kind, raw, "")
}

func (proxy *mediaImageProxy) protectedArtwork(kind, raw, session string) string {
	if proxy == nil || proxy.config == nil || kind != "emby" && kind != "jellyfin" && kind != "plex" {
		return ""
	}
	source, ok := mediaImageSource(raw)
	if !ok {
		return ""
	}
	encoded := base64.RawURLEncoding.EncodeToString([]byte(source))
	path, scope := "/api/v1/dashboard/image", ""
	if session != "" {
		path, scope = classicArtworkPath, artworkSessionScope(session)
	} else if proxy.classic {
		path = classicArtworkPath
	}
	query := url.Values{"source": {encoded}, "kind": {kind}, "signature": {proxy.sign(scope + kind + ":" + encoded)}}
	return path + "?" + query.Encode()
}

func newMediaImageProxy(transport http.RoundTripper) (*mediaImageProxy, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("create media image signing key: %w", err)
	}

	cookieCipher, err := newArtworkCookieCipher()
	if err != nil {
		return nil, err
	}
	return &mediaImageProxy{
		artworkCookies: cookieCipher,
		classicCache:   new(classicImageCache),
		publicImages:   newPublicMediaTransport(),
		secret:         secret,
		client: &http.Client{
			Transport: transport,
			Timeout:   15 * time.Second,
			CheckRedirect: func(request *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return http.ErrUseLastResponse
				}
				if len(via) > 0 && !strings.EqualFold(request.URL.Hostname(), via[0].URL.Hostname()) {
					return fmt.Errorf("media image redirect changed host")
				}
				return nil
			},
		},
	}, nil
}

func (proxy *mediaImageProxy) rewrite(raw string) string {
	source, ok := mediaImageSource(raw)
	if !ok {
		return ""
	}
	encoded := base64.RawURLEncoding.EncodeToString([]byte(source))
	query := url.Values{
		"source":    {encoded},
		"signature": {proxy.sign(encoded)},
	}
	return "/api/v1/dashboard/image?" + query.Encode()
}

func (proxy *mediaImageProxy) serveHTTP(response http.ResponseWriter, request *http.Request) {
	proxy.serveSigned(response, request, "")
}

func (proxy *mediaImageProxy) serveSigned(response http.ResponseWriter, request *http.Request, scope string) {
	encoded := request.URL.Query().Get("source")
	kind := request.URL.Query().Get("kind")
	signature := request.URL.Query().Get("signature")
	signedValue := encoded
	if kind != "" {
		signedValue = kind + ":" + encoded
	}
	if encoded == "" || !proxy.valid(scope+signedValue, signature) {
		http.Error(response, "invalid image signature", http.StatusForbidden)
		return
	}

	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		http.Error(response, "invalid image source", http.StatusBadRequest)
		return
	}
	source, err := url.Parse(string(decoded))
	if err != nil || (source.Scheme != "http" && source.Scheme != "https") || source.Host == "" {
		http.Error(response, "invalid image source", http.StatusBadRequest)
		return
	}

	if kind != "" {
		response.Header().Set("Cache-Control", "private, no-cache")
	} else {
		response.Header().Set("Cache-Control", "public, max-age=86400")
	}
	etag := `"` + signature + `"`
	response.Header().Set("ETag", etag)
	if request.Header.Get("If-None-Match") == etag {
		response.WriteHeader(http.StatusNotModified)
		return
	}

	content, contentType, status, err := proxy.imageContent(request.Context(), source, kind)
	if err != nil {
		http.Error(response, err.Error(), status)
		return
	}

	response.Header().Set("Content-Type", contentType)
	response.WriteHeader(http.StatusOK)
	_, _ = response.Write(content)
}

func (proxy *mediaImageProxy) imageContent(ctx context.Context, source *url.URL, kind string) ([]byte, string, int, error) {
	upstreamRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, source.String(), nil)
	if err != nil {
		return nil, "", http.StatusBadRequest, errors.New("invalid image request")
	}
	if kind != "" {
		if proxy.config == nil || kind != "emby" && kind != "jellyfin" && kind != "plex" {
			return nil, "", http.StatusForbidden, errors.New("invalid image source")
		}
		snapshot, err := proxy.config.Snapshot()
		if err != nil {
			return nil, "", http.StatusBadGateway, errors.New("image source is unavailable")
		}
		configuration := objectValue(snapshot[kind])
		if dashboardPlexAccount(kind, configuration) {
			client, e := proxy.plex.connect(ctx, configuration, proxy.client.Transport)
			if e != nil || client.AuthorizeArtwork(upstreamRequest) != nil {
				return nil, "", http.StatusForbidden, errors.New("invalid Plex artwork source")
			}
		} else {
			configuredHost := strings.TrimSpace(text(configuration["host"]))
			if !strings.Contains(configuredHost, "://") {
				configuredHost = "http://" + configuredHost
			}
			configured, err := url.Parse(configuredHost)
			if err != nil || !strings.EqualFold(source.Host, configured.Host) || source.Scheme != configured.Scheme {
				return nil, "", http.StatusForbidden, errors.New("invalid image source")
			}
			credential := text(configuration["api_key"])
			if kind == "plex" {
				credential = text(configuration["token"])
			}
			if credential == "" {
				return nil, "", http.StatusBadGateway, errors.New("image source is unavailable")
			}
			if kind == "plex" {
				upstreamRequest.Header.Set("X-Plex-Token", credential)
			} else {
				upstreamRequest.Header.Set("X-Emby-Token", credential)
			}
		}
	}
	client := *proxy.client
	if kind != "" {
		client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
			if len(via) >= 3 || !strings.EqualFold(source.Host, next.URL.Host) || source.Scheme != next.URL.Scheme {
				return http.ErrUseLastResponse
			}
			return nil
		}
	}
	upstream, err := client.Do(upstreamRequest)
	if err != nil {
		return nil, "", http.StatusBadGateway, errors.New("image source is unavailable")
	}
	defer upstream.Body.Close()
	if upstream.StatusCode < 200 || upstream.StatusCode >= 300 {
		return nil, "", http.StatusBadGateway, errors.New("image source is unavailable")
	}

	content, err := io.ReadAll(io.LimitReader(upstream.Body, maxMediaImageSize+1))
	if err != nil || len(content) > maxMediaImageSize {
		return nil, "", http.StatusBadGateway, errors.New("image is too large")
	}
	contentType := upstream.Header.Get("Content-Type")
	if !strings.HasPrefix(strings.ToLower(contentType), "image/") {
		contentType = http.DetectContentType(content)
	}
	if !strings.HasPrefix(strings.ToLower(contentType), "image/") {
		return nil, "", http.StatusUnsupportedMediaType, errors.New("source is not an image")
	}

	return content, contentType, 200, nil
}

// The Flask adapter supplies its own random, process-lifetime image key to both
// helpers. It never sends that key to the browser or uses an account password for signing.
func legacyDashboardImages(store *config.Store, key string) (*mediaImageProxy, error) {
	secret, err := hex.DecodeString(key)
	if err != nil || len(secret) != 32 {
		return nil, errors.New("invalid classic artwork key")
	}
	p, err := newMediaImageProxy(nil)
	if err != nil {
		return nil, err
	}
	p.secret = secret
	p.config = store
	p.classic = true
	return p, nil
}

func legacyDashboardArtwork(ctx context.Context, p *mediaImageProxy, fields map[string]any, out io.Writer) error {
	kind, encoded, sig := text(fields["kind"]), text(fields["source"]), text(fields["signature"])
	if kind == "" || encoded == "" || !p.valid(kind+":"+encoded, sig) {
		return errors.New("invalid artwork signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return err
	}
	source, err := url.Parse(string(raw))
	if err != nil {
		return err
	}
	content, typ, _, err := p.imageContent(ctx, source, kind)
	if err != nil {
		return err
	}
	// A JSON header followed by the original bytes avoids re-encoding large images.
	if err = json.NewEncoder(out).Encode(typ); err != nil {
		return err
	}
	_, err = out.Write(content)
	return err
}

func (proxy *mediaImageProxy) sign(value string) string {
	mac := hmac.New(sha256.New, proxy.secret)
	_, _ = mac.Write([]byte(value))
	return hex.EncodeToString(mac.Sum(nil))
}

func (proxy *mediaImageProxy) valid(value, signature string) bool {
	provided, err := hex.DecodeString(signature)
	if err != nil {
		return false
	}
	expected, _ := hex.DecodeString(proxy.sign(value))
	return hmac.Equal(provided, expected)
}

func mediaImageSource(raw string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	if (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" {
		return parsed.String(), true
	}

	target := parsed.Query().Get("url")
	parsedTarget, err := url.Parse(target)
	if err != nil || (parsedTarget.Scheme != "http" && parsedTarget.Scheme != "https") || parsedTarget.Host == "" {
		return "", false
	}
	return parsedTarget.String(), true
}
