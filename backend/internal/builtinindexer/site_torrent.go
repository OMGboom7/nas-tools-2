package builtinindexer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
	"github.com/0xforee/nas-tools/backend/internal/torrentmeta"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

type SiteTorrentRequest struct {
	URL, Cookie, UA, Referer, Directory string
	Headers, Proxies                    map[string]string
}
type SiteTorrent struct {
	Filename string   `json:"-"`
	Path     string   `json:"path,omitempty"`
	Magnet   string   `json:"magnet,omitempty"`
	Folder   string   `json:"folder,omitempty"`
	Files    []string `json:"files,omitempty"`
	Content  []byte   `json:"-"`
}

func cacheSiteTorrent(dir string, file siteTorrentFile) (result SiteTorrent, err error) {
	if file.magnet != "" {
		result.Magnet = file.magnet
		return
	}
	result.Folder, result.Files, err = torrentmeta.DownloadLayout(file.content)
	if err != nil {
		return result, err
	}
	if !safeTorrentBasename(file.filename) {
		file.filename = result.Folder
		if file.filename == "" {
			file.filename = filepath.Base(result.Files[0])
		}
		if !safeTorrentBasename(file.filename) {
			file.filename = "download.torrent"
		}
	}
	if !strings.HasSuffix(strings.ToLower(file.filename), ".torrent") {
		file.filename += ".torrent"
	}
	result.Filename = file.filename
	if dir == "" {
		result.Content = file.content
		return
	}
	result.Path, err = saveSiteTorrentFile(dir, file)
	if err == nil {
		result.Content = file.content
	}
	return
}

func validTorrentHTTP(u *url.URL) bool {
	return u != nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && len(u.String()) <= 16<<10
}
func validTorrentMagnet(raw string) bool {
	return len(raw) <= 16<<10 && strings.HasPrefix(raw, "magnet:?") && !strings.ContainsAny(raw, "\r\n\t ") && torrentmeta.MagnetInfoHash(raw) != ""
}

// Only submit the first download confirmation to the site that served it.
// Hidden identifiers and cookies must stay on that origin.
func torrentConfirmation(data []byte, contentType string, current *url.URL) (*url.URL, url.Values, error) {
	var reader io.Reader = bytes.NewReader(data)
	if !utf8.Valid(data) || strings.Contains(strings.ToLower(contentType), "charset=") {
		decoded, err := charset.NewReader(reader, contentType)
		if err != nil {
			return nil, nil, ErrResponse
		}
		reader = decoded
	}
	body, err := io.ReadAll(io.LimitReader(reader, (1<<20)+1))
	if err != nil || len(body) > 1<<20 || !bytes.Contains(body, []byte("下载种子文件")) {
		return nil, nil, ErrResponse
	}
	root, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, nil, ErrResponse
	}
	var form *html.Node
	for node := range root.Descendants() {
		if node.Type == html.ElementNode && node.Data == "form" {
			form = node
			break
		}
	}
	if form == nil {
		return nil, nil, ErrResponse
	}
	attr := func(node *html.Node, name string) (string, bool) {
		for _, a := range node.Attr {
			if a.Key == name {
				return a.Val, true
			}
		}
		return "", false
	}
	action, ok := attr(form, "action")
	if !ok {
		return nil, nil, ErrResponse
	}
	next := current
	if action != "" && action != "?" {
		next, err = current.Parse(action)
	}
	if err != nil || !validTorrentHTTP(next) || !sameOrigin(current, next) {
		return nil, nil, ErrResponse
	}
	values := url.Values{}
	for node := range form.Descendants() {
		if node.Type != html.ElementNode || node.Data != "input" {
			continue
		}
		name, ok := attr(node, "name")
		value, hasValue := attr(node, "value")
		if ok && hasValue && name != "" {
			values.Set(name, value)
		}
	}
	if len(values) == 0 {
		return nil, nil, ErrResponse
	}
	return next, values, nil
}

func siteTorrentName(header string, address *url.URL) string {
	_, params, _ := mime.ParseMediaType(header)
	name := params["filename"]
	if raw, err := url.PathUnescape(name); err == nil {
		name = raw
	}
	if name == "" && strings.HasSuffix(strings.ToLower(address.Path), ".torrent") {
		name = filepath.Base(address.Path)
	}
	return name
}

func FetchSiteTorrent(ctx context.Context, q SiteTorrentRequest, transport http.RoundTripper) (SiteTorrent, error) {
	if !filepath.IsAbs(q.Directory) {
		return SiteTorrent{}, ErrConfig
	}
	return fetchSiteTorrent(ctx, q, transport)
}

// ReadSiteTorrent validates the same redirects, confirmation form and file layout without caching a file.
func ReadSiteTorrent(ctx context.Context, q SiteTorrentRequest, transport http.RoundTripper) (SiteTorrent, error) {
	q.Directory = ""
	return fetchSiteTorrent(ctx, q, transport)
}
func fetchSiteTorrent(ctx context.Context, q SiteTorrentRequest, transport http.RoundTripper) (SiteTorrent, error) {
	var empty SiteTorrent
	if validTorrentMagnet(q.URL) {
		return SiteTorrent{Magnet: q.URL}, nil
	}
	origin, err := url.Parse(q.URL)
	if err != nil || !validTorrentHTTP(origin) {
		return empty, ErrConfig
	}
	if len(q.Proxies) > 0 {
		if transport == nil {
			transport = http.DefaultTransport
		}
		base, ok := transport.(*http.Transport)
		if !ok {
			return empty, ErrConfig
		}
		t := base.Clone()
		t.Proxy = func(r *http.Request) (*url.URL, error) {
			host := r.URL.Hostname()
			if strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback() {
				return nil, nil
			}
			raw := q.Proxies[r.URL.Scheme]
			if raw == "" {
				return http.ProxyFromEnvironment(r)
			}
			return siteconfig.ProxyURL(raw)
		}
		defer t.CloseIdleConnections()
		transport = t
	}
	client := http.Client{Transport: transport, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	current := origin
	var form url.Values
	confirmed := false
	auth := true
	for redirects := 0; redirects <= 10; {
		method := http.MethodGet
		var payload io.Reader
		if form != nil {
			method = http.MethodPost
			payload = strings.NewReader(form.Encode())
		}
		req, err := http.NewRequestWithContext(ctx, method, current.String(), payload)
		if err != nil {
			return empty, ErrConfig
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
		req.Header.Set("User-Agent", q.UA)
		if auth {
			for name, value := range q.Headers {
				req.Header.Set(name, value)
			}
			if q.Cookie != "" {
				req.Header.Set("Cookie", q.Cookie)
			}
			if q.Referer != "" {
				req.Header.Set("Referer", q.Referer)
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return empty, ctx.Err()
			}
			return empty, ErrResponse
		}
		switch resp.StatusCode {
		case 301, 302, 303, 307, 308:
			resp.Body.Close()
			loc := resp.Header.Get("Location")
			if validTorrentMagnet(loc) {
				return SiteTorrent{Magnet: loc}, nil
			}
			next, e := current.Parse(loc)
			if loc == "" || e != nil || !validTorrentHTTP(next) {
				return empty, ErrResponse
			}
			if form != nil && (resp.StatusCode == 307 || resp.StatusCode == 308) {
				if !sameOrigin(current, next) {
					return empty, ErrResponse
				}
			} else {
				form = nil
			}
			auth = auth && sameOrigin(origin, next)
			current = next
			redirects++
			continue
		case http.StatusOK:
		default:
			resp.Body.Close()
			return empty, MTeamHTTPStatus(resp.StatusCode)
		}
		body, e := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
		resp.Body.Close()
		if e != nil || len(body) == 0 || len(body) > 8<<20 {
			return empty, ErrResponse
		}
		if bytes.HasPrefix(body, []byte("magnet:?")) && validTorrentMagnet(string(body)) {
			return SiteTorrent{Magnet: string(body)}, nil
		}
		if body[0] == 'd' {
			return cacheSiteTorrent(q.Directory, siteTorrentFile{content: body, filename: siteTorrentName(resp.Header.Get("Content-Disposition"), current)})
		}
		if confirmed || len(body) > 1<<20 {
			return empty, ErrResponse
		}
		current, form, err = torrentConfirmation(body, resp.Header.Get("Content-Type"), current)
		if err != nil {
			return empty, err
		}
		confirmed = true
	}
	return empty, ErrResponse
}

func SiteTorrentCommand(ctx context.Context, in io.Reader, out io.Writer) error {
	var q SiteTorrentRequest
	input := &io.LimitedReader{R: in, N: 128 << 10}
	d := json.NewDecoder(input)
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || input.N == 0 {
		return ErrConfig
	}
	result, err := FetchSiteTorrent(ctx, q, nil)
	var status MTeamHTTPStatus
	if errors.As(err, &status) {
		return json.NewEncoder(out).Encode(map[string]int{"status": int(status)})
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
