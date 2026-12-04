package httpserver

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/builtinindexer"
	"github.com/0xforee/nas-tools/backend/internal/searchresults"
	"github.com/0xforee/nas-tools/backend/internal/torrentmeta"
)

func (a classicWebDownloads) torrent(ctx context.Context, i classicWebItem, sources []searchresults.Source, cfg map[string]any) (builtinindexer.SiteTorrent, int64, error) {
	var p builtinindexer.SiteTorrent
	if strings.HasPrefix(i.Enclosure, "magnet:?") {
		p.Magnet = i.Enclosure
		return p, 0, nil
	}
	u, err := url.Parse(i.Enclosure)
	if err != nil {
		return p, 0, err
	}
	sites, err := a.service.sites.List(ctx)
	if err != nil {
		return p, 0, err
	}
	transport := a.service.client.Transport
	origin := &url.URL{}
	app := objectValue(cfg["app"])
	q := builtinindexer.SiteTorrentRequest{URL: i.Enclosure, UA: text(app["user_agent"])}
	var siteID int64
	for _, site := range sites {
		if !siteMatchesMTeamDownload(site, i.Enclosure) && !subscriptionSiteOriginAllowed(site, i.Enclosure) {
			continue
		}
		note, ua, err := indexerSiteSettings(site.Note, app)
		if err != nil {
			return p, 0, err
		}
		if builtinindexer.IsMTeamDownload(i.Enclosure) || truthy(note["chrome"]) || note["chrome"] == "Y" {
			b, err := a.service.fetchSiteTorrent(ctx, site, i.Enclosure)
			if err != nil {
				return p, 0, err
			}
			if strings.HasPrefix(string(b), "magnet:?") {
				p.Magnet = string(b)
			} else {
				p.Content = b
				p.Folder, p.Files, err = torrentmeta.DownloadLayout(b)
			}
			return p, site.ID, err
		}
		if err = a.service.siteLimits.Wait(ctx, a.service.sites, site.ID); err != nil {
			return p, 0, err
		}
		if truthy(note["proxy"]) || note["proxy"] == "Y" {
			transport, err = siteProxyTransport(transport, objectValue(app["proxies"]), u.Scheme)
			if err != nil {
				return p, 0, err
			}
		}
		origin = u
		siteID = site.ID
		q.UA = ua
		q.Cookie = site.Cookie
		if (truthy(note["referer"]) || note["referer"] == "Y") && subscriptionSiteOriginAllowed(site, i.PageURL) {
			q.Referer = i.PageURL
		}
		break
	}
	// Private indexer URLs are accepted only when that indexer actually returned
	// this enclosure and the current configuration still names the same origin.
	if siteID == 0 && i.requireSite {
		return p, 0, errSiteLinkNotAllowed
	}
	if siteID == 0 {
		for _, plugin := range []string{"Prowlarr", "Jackett"} {
			observed := false
			for _, src := range sources {
				if strings.HasSuffix(src.IndexerID, "-"+strings.ToLower(plugin)) {
					observed = true
					break
				}
			}
			if !observed {
				continue
			}
			raw, err := a.service.systemConfig.Get(ctx, "plugin."+plugin)
			if err != nil {
				return p, 0, err
			}
			var settings map[string]any
			if json.Unmarshal([]byte(raw), &settings) != nil {
				continue
			}
			base, err := url.Parse(text(settings["host"]))
			if err == nil && base.Scheme == u.Scheme && strings.EqualFold(base.Host, u.Host) {
				origin = u
				break
			}
		}
	}
	session := newSubtitleSiteSession(origin, "", "", transport)
	defer session.close()
	p, err = builtinindexer.ReadSiteTorrent(ctx, q, session)
	return p, siteID, err
}
