package httpserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const classicImagePath = "/img"
const classicImageCookie = "nastool_image"

var (
	itemArtwork = regexp.MustCompile("^(?:/emby|/jellyfin)?/Items/[a-zA-Z0-9_-]+/Images/(?:Primary|Backdrop|Thumb|Logo|Banner|Art|Disc)(?:/[0-9]+)?$")
	plexArtwork = regexp.MustCompile("^/library/metadata/[a-zA-Z0-9_-]+/(?:thumb|art|banner)(?:/[0-9]+)?$")
	tmdbArtwork = regexp.MustCompile("(?i)^/t/p/(?:original|[wh][0-9]+)/[a-z0-9_-]+[.](?:jpg|jpeg|png|webp|avif)$")
)

type classicImage struct {
	body      []byte
	mime, tag string
	expires   time.Time
}

type classicImageCache struct {
	mu      sync.Mutex
	entries map[[32]byte]classicImage
	order   [][32]byte // oldest first, at most 128 entries
	size    int
}

func (c *classicImageCache) remove(key [32]byte) {
	c.size -= len(c.entries[key].body)
	delete(c.entries, key)
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			return
		}
	}
}

func (c *classicImageCache) get(key [32]byte) (classicImage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	img, ok := c.entries[key]
	if ok {
		c.remove(key)
		if img.expires.After(time.Now()) {
			c.insert(key, img)
			return img, true
		}
	}
	return classicImage{}, false
}

func (c *classicImageCache) insert(key [32]byte, img classicImage) {
	c.entries[key] = img
	c.order = append(c.order, key)
	c.size += len(img.body)
}

func (c *classicImageCache) put(key [32]byte, img classicImage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[[32]byte]classicImage)
	}
	if _, exists := c.entries[key]; exists {
		c.remove(key)
	}
	c.insert(key, img)
	for len(c.order) > 128 || c.size > 48<<20 {
		c.remove(c.order[0])
	}
}

func configuredImagePath(source *url.URL, base string, pattern *regexp.Regexp) bool {
	if base == "" || source.RawPath != "" {
		return false
	}
	if !strings.Contains(base, "://") {
		base = "http://" + base
	}
	u, err := url.Parse(base)
	if err != nil || !strings.EqualFold(source.Host, u.Host) || source.Scheme != u.Scheme {
		return false
	}
	relative, ok := strings.CutPrefix(source.Path, strings.TrimRight(u.Path, "/"))
	return ok && pattern.MatchString(relative)
}

func configuredClassicImage(source *url.URL, config map[string]any) bool {
	for _, kind := range []string{"emby", "jellyfin", "plex"} {
		server := objectValue(config[kind])
		pattern := itemArtwork
		if kind == "plex" {
			pattern = plexArtwork
		}
		for _, field := range []string{"host", "play_host"} {
			if configuredImagePath(source, text(server[field]), pattern) {
				return true
			}
		}
	}
	return configuredImagePath(source, text(objectValue(config["app"])["tmdb_image_url"]), tmdbArtwork)
}

func validClassicImageURL(u *url.URL) bool {
	return u != nil && u.Hostname() != "" && u.User == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Fragment == ""
}

func setClassicImageReferer(req *http.Request) {
	req.Header.Del("Referer")
	host := strings.ToLower(req.URL.Hostname())
	for _, base := range []string{"douban.com", "doubanio.com"} {
		if host == base || strings.HasSuffix(host, "."+base) {
			req.Header.Set("Referer", "https://movie.douban.com")
			return
		}
	}
}

func (p *mediaImageProxy) fetchClassicImage(ctx context.Context, source *url.URL, local bool) (classicImage, int) {
	transport := p.publicImages
	if local {
		transport = p.client.Transport
	}
	client := http.Client{Transport: transport, Timeout: p.client.Timeout, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if local || len(via) >= 4 || !validClassicImageURL(r.URL) {
			return http.ErrUseLastResponse
		}
		setClassicImageReferer(r)
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source.String(), nil)
	if err != nil {
		return classicImage{}, 400
	}
	setClassicImageReferer(req)
	res, err := client.Do(req)
	if errors.Is(err, errSiteLinkNotAllowed) {
		return classicImage{}, 403
	}
	if err != nil {
		return classicImage{}, 502
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return classicImage{}, 502
	}
	if res.ContentLength > maxMediaImageSize {
		return classicImage{}, 413
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxMediaImageSize+1))
	if err != nil {
		return classicImage{}, 502
	}
	if len(body) > maxMediaImageSize {
		return classicImage{}, 413
	}
	mime := http.DetectContentType(body)
	if len(body) >= 16 && string(body[4:8]) == "ftyp" && (string(body[8:12]) == "avif" || string(body[8:12]) == "avis") {
		mime = "image/avif"
	}
	if !strings.HasPrefix(mime, "image/") {
		return classicImage{}, 415
	}
	hash := sha256.Sum256(body)
	return classicImage{body: body, mime: mime, tag: "\"" + hex.EncodeToString(hash[:]) + "\"", expires: time.Now().Add(7 * 24 * time.Hour)}, 200
}

func (s dashboardService) serveClassicImage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Vary", "Authorization, Cookie")
	if s.auth == nil || s.images.config == nil {
		writeAPIError(w, 503, 503, "图片服务不可用")
		return
	}
	token := s.images.imageToken(r, classicImageCookie, classicImagePath)
	if _, err := s.auth.service.VerifyToken(token); err != nil {
		writeAPIError(w, 401, 401, "登录已失效")
		return
	}
	raw := r.URL.Query().Get("url")
	source, err := url.Parse(raw)
	if err != nil || !validClassicImageURL(source) {
		http.Error(w, "invalid image URL", 400)
		return
	}
	settings, err := s.images.config.Snapshot()
	if err != nil {
		http.Error(w, "image settings unavailable", 503)
		return
	}
	local := configuredClassicImage(source, settings)
	scope := "public"
	if local {
		scope = token
	}
	key := sha256.Sum256([]byte(scope + "\x00" + raw))
	img, ok := s.images.classicCache.get(key)
	if !ok {
		var status int
		img, status = s.images.fetchClassicImage(r.Context(), source, local)
		if status != 200 {
			http.Error(w, "image unavailable", status)
			return
		}
		s.images.classicCache.put(key, img)
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", img.mime)
	w.Header().Set("ETag", img.tag)
	w.Header().Set("Cache-Control", "private, no-cache")
	legacyHash := sha256.Sum256([]byte(raw))
	if strings.Trim(r.Header.Get("If-None-Match"), "\"") == hex.EncodeToString(legacyHash[:]) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(img.body))
}
