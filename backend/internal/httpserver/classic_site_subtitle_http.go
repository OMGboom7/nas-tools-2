package httpserver

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/opensubtitles"
)

type subtitleSiteSession struct {
	page          *url.URL
	cookie, agent string
	site          http.RoundTripper
	external      *http.Transport
}

func newSubtitleSiteSession(page *url.URL, cookie, agent string, site http.RoundTripper) *subtitleSiteSession {
	if site == nil {
		site = http.DefaultTransport
	}
	// A detail page may point at a public subtitle host. Resolve and connect
	// to the same checked address, without the tracker proxy or credentials.
	external := newPublicMediaTransport()
	return &subtitleSiteSession{page: page, cookie: cookie, agent: agent, site: site, external: external}
}

func (s *subtitleSiteSession) close() { s.external.CloseIdleConnections() }

func newPublicMediaTransport() *http.Transport {
	return &http.Transport{DialContext: subtitlePublicDial, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 30 * time.Second, ForceAttemptHTTP2: true}
}

func subtitlePublicDial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	for _, ip := range addrs {
		ip = ip.Unmap()
		if !publicSubtitleAddress(ip) {
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errSiteLinkNotAllowed
}

// Exclude shared address space, benchmarking networks, translation/tunnel
// addresses and reserved blocks as well as LAN, loopback and link-local IPs.
var subtitleNonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
}

func publicSubtitleAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip) {
		return false
	}
	for _, reserved := range subtitleNonPublic {
		if reserved.Contains(ip) {
			return false
		}
	}
	return true
}

func (s *subtitleSiteSession) local(u *url.URL) bool {
	return s.page.Scheme == u.Scheme && strings.EqualFold(s.page.Host, u.Host)
}

func (s *subtitleSiteSession) RoundTrip(req *http.Request) (*http.Response, error) {
	if s.local(req.URL) {
		return s.site.RoundTrip(req)
	}
	clean := req.Clone(req.Context())
	clean.Header.Del("Cookie")
	clean.Header.Del("Referer")
	clean.Header.Del("Authorization")
	return s.external.RoundTrip(clean)
}

func (s *subtitleSiteSession) get(ctx context.Context, u *url.URL, limit int64, detail bool) ([]byte, http.Header, error) {
	client := http.Client{Transport: s, Timeout: 20 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.User != nil || req.URL.Hostname() == "" || req.URL.Scheme != "https" && req.URL.Scheme != "http" || detail && !s.local(req.URL) {
			return errSiteLinkNotAllowed
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", s.agent)
	if s.local(u) && s.cookie != "" {
		req.Header.Set("Cookie", s.cookie)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, nil, errors.New("subtitle request failed")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, nil, opensubtitles.ErrResponse
	}
	if res.ContentLength > limit {
		return nil, nil, opensubtitles.ErrLimit
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > limit {
		return nil, nil, opensubtitles.ErrLimit
	}
	return data, res.Header, nil
}
