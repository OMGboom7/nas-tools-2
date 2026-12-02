package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/0xforee/nas-tools/backend/internal/builtinindexer"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/opensubtitles"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// Directory is the downloader's mapped local root; Folder is an optional
// torrent directory. Attachment and archive names can only select basenames.
type siteSubtitleJob struct {
	Site                    int64
	Page, Directory, Folder string
}

func classicSiteSubtitleCommand(ctx context.Context, path, dbPath string, in io.Reader, out io.Writer) error {
	var job siteSubtitleJob
	r := &io.LimitedReader{R: in, N: 64 << 10}
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if d.Decode(&job) != nil || d.Decode(new(any)) != io.EOF || r.N == 0 {
		return opensubtitles.ErrConfig
	}
	store, err := siteconfig.Open(dbPath)
	if err != nil {
		return err
	}
	defer store.Close()
	settings, err := config.NewStore(path).Snapshot()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err = job.download(ctx, store, objectValue(settings["app"]), nil); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(true)
}

func (q siteSubtitleJob) download(ctx context.Context, sites *siteconfig.Store, app map[string]any, transport http.RoundTripper) error {
	if q.Site <= 0 || q.Directory == "" || len(q.Directory) > 4096 || len(q.Page) > 16<<10 || (q.Folder != "" && !subtitleBasename(q.Folder)) {
		return opensubtitles.ErrConfig
	}
	site, err := sites.Get(ctx, q.Site)
	if err != nil {
		return err
	}
	note, ua, err := indexerSiteSettings(site.Note, app)
	if err != nil {
		return err
	}
	if note["subtitle"] != "Y" && !truthy(note["subtitle"]) {
		return nil
	}
	if !subscriptionSiteOriginAllowed(site, q.Page) {
		return errSiteLinkNotAllowed
	}
	wait, err := sites.AdmitRequest(ctx, q.Site, time.Now)
	if err != nil || wait > 0 {
		return err
	}
	page, err := url.Parse(q.Page)
	if err != nil {
		return err
	}
	session := newSubtitleSiteSession(page, site.Cookie, ua, transport)
	defer session.close()
	data, header, err := session.get(ctx, page, 4<<20, true)
	if err != nil {
		return err
	}
	links, err := siteSubtitleLinks(ctx, data, header.Get("Content-Type"), page)
	if err != nil {
		return err
	}
	var failure error
	var target *os.Root
	var dir *os.File
	defer func() {
		if target != nil {
			dir.Close()
			target.Close()
		}
	}()
	for _, u := range links {
		if err := ctx.Err(); err != nil {
			return err
		}
		body, h, err := session.get(ctx, u, opensubtitles.MaxDownload, false)
		if err != nil {
			failure = err
			continue
		}
		files, err := siteSubtitleFiles(body, h.Get("Content-Disposition"), u)
		if err != nil {
			failure = err
			continue
		}
		for _, file := range files {
			if target == nil {
				target, dir, err = q.openDestination()
				if err != nil {
					return err
				}
			}
			// The original client strips the subtitle extension and then the
			// last suffix from its stem, e.g. Film.zh.srt is saved as Film.srt.
			stem := strings.TrimSuffix(file.Name, path.Ext(file.Name))
			if i := strings.LastIndexByte(stem, '.'); i > 0 {
				stem = stem[:i]
			}
			name := stem + path.Ext(file.Name)
			if !subtitleBasename(name) {
				failure = opensubtitles.ErrResponse
				continue
			}
			err = classicPublishSubtitle(target, dir, name, file.Data, func() error {
				if err := ctx.Err(); err != nil {
					return err
				}
				original, err := dir.Stat()
				if err != nil {
					return err
				}
				current, err := os.Stat(filepath.Join(q.Directory, q.Folder))
				if err != nil || !os.SameFile(original, current) {
					return opensubtitles.ErrState
				}
				return nil
			})
			if err != nil {
				failure = err
			}
		}
	}
	return failure
}

func (q siteSubtitleJob) openDestination() (*os.Root, *os.File, error) {
	if err := os.MkdirAll(q.Directory, 0755); err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(q.Directory)
	if err != nil {
		return nil, nil, err
	}
	if q.Folder != "" {
		if err = root.Mkdir(q.Folder, 0755); err != nil && !errors.Is(err, os.ErrExist) {
			root.Close()
			return nil, nil, err
		}
		info, err := root.Lstat(q.Folder)
		if err != nil || !info.IsDir() {
			root.Close()
			return nil, nil, opensubtitles.ErrState
		}
		child, err := root.OpenRoot(q.Folder)
		root.Close()
		if err != nil {
			return nil, nil, err
		}
		opened, err := child.Stat(".")
		if err != nil || !os.SameFile(info, opened) {
			child.Close()
			return nil, nil, opensubtitles.ErrState
		}
		root = child
	}
	dir, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, nil, err
	}
	return root, dir, nil
}

func subtitleBasename(name string) bool {
	return name != "" && name != "." && filepath.IsLocal(name) && filepath.Base(name) == name && !strings.ContainsAny(name, `/\:`) && !strings.ContainsFunc(name, unicode.IsControl)
}

func siteSubtitleFiles(raw []byte, disposition string, u *url.URL) ([]opensubtitles.File, error) {
	_, params, _ := mime.ParseMediaType(disposition)
	name := params["filename"]
	if name == "" {
		name = path.Base(u.Path)
	}
	if !subtitleBasename(name) {
		return nil, opensubtitles.ErrResponse
	}
	if strings.EqualFold(path.Ext(name), ".zip") {
		return opensubtitles.Archive(raw)
	}
	ext := opensubtitles.Extension(name)
	if ext == "" {
		return nil, nil
	}
	if !opensubtitles.SubtitleBytes(raw) {
		return nil, opensubtitles.ErrResponse
	}
	return []opensubtitles.File{{Name: name, Extension: ext, Data: raw}}, nil
}

func siteSubtitleLinks(ctx context.Context, data []byte, contentType string, page *url.URL) ([]*url.URL, error) {
	if !utf8.Valid(data) || strings.Contains(strings.ToLower(contentType), "charset=") {
		r, err := charset.NewReader(bytes.NewReader(data), contentType)
		if err != nil {
			return nil, err
		}
		data, err = io.ReadAll(io.LimitReader(r, (4<<20)+1))
		if err != nil {
			return nil, err
		}
	}
	doc, err := builtinindexer.ParseDocument(ctx, data)
	if err != nil {
		return nil, err
	}
	origin := &url.URL{Scheme: page.Scheme, Host: page.Host, Path: "/"}
	links := []*url.URL{}
	seen := map[string]bool{}
	cells, err := builtinindexer.Select(ctx, doc.Root, "td.rowhead")
	if err != nil {
		return nil, err
	}
	for _, cell := range cells {
		match := false
		for n := cell.FirstChild; n != nil; n = n.NextSibling {
			if n.Type == html.TextNode && strings.TrimSpace(n.Data) == "字幕" {
				match = true
				break
			}
		}
		if !match {
			continue
		}
		for sibling := cell.NextSibling; sibling != nil; sibling = sibling.NextSibling {
			if sibling.Type != html.ElementNode || sibling.Data != "td" {
				continue
			}
			anchors, err := builtinindexer.Select(ctx, sibling, "a[href]")
			if err != nil {
				return nil, err
			}
			for _, a := range anchors {
				for _, attr := range a.Attr {
					if attr.Key != "href" || attr.Val == "" || len(attr.Val) > 16<<10 {
						continue
					}
					u, err := origin.Parse(attr.Val)
					if err != nil || u.User != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" {
						continue
					}
					u.Fragment = ""
					if !seen[u.String()] {
						if len(links) >= 128 {
							return nil, opensubtitles.ErrLimit
						}
						links = append(links, u)
						seen[u.String()] = true
					}
				}
			}
		}
	}
	return links, nil
}
