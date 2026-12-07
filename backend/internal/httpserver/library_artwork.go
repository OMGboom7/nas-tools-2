package httpserver

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"strings"
)

const classicArtworkPath = "/library-artwork"
const classicArtworkCookie = "nastool_artwork"

// A plain <img> cannot set Authorization. Only the classic image handler can
// open this cookie. The account service still checks expiration and revocation.
func newArtworkCookieCipher() (cipher.AEAD, error) {
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func artworkSessionScope(token string) string { return classicArtworkPath + "\x00" + token + "\x00" }

func (p *mediaImageProxy) setArtworkCookie(w http.ResponseWriter, r *http.Request, token string) {
	sealed := p.artworkCookies.Seal(nil, nil, []byte(token), nil)
	http.SetCookie(w, &http.Cookie{
		Name: classicArtworkCookie, Value: base64.RawURLEncoding.EncodeToString(sealed), Path: classicArtworkPath,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	})
}

func (p *mediaImageProxy) artworkToken(r *http.Request) string {
	if token := r.Header.Get("Authorization"); token != "" {
		return token
	}
	c, err := r.Cookie(classicArtworkCookie)
	if err != nil {
		return ""
	}
	sealed, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return ""
	}
	token, err := p.artworkCookies.Open(nil, nil, sealed, nil)
	if err != nil {
		return ""
	}
	return string(token)
}

func (s dashboardService) serveClassicArtwork(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if s.auth == nil {
		writeAPIError(w, 503, 503, "媒体库服务不可用")
		return
	}
	token := s.images.artworkToken(r)
	if _, err := s.auth.service.VerifyToken(token); err != nil {
		writeAPIError(w, 401, 401, "登录已失效")
		return
	}
	q := r.URL.Query()
	kind := q.Get("kind")
	if kind != "emby" && kind != "jellyfin" && kind != "plex" {
		http.Error(w, "invalid image source", 403)
		return
	}
	s.images.serveSigned(w, r, artworkSessionScope(token))
}
