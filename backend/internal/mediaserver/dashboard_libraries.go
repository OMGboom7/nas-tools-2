package mediaserver

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type DashboardLibrary struct {
	SyncLibrary
	Link   string   `json:"link"`
	Images []string `json:"images"`
}

func (client *Client) DashboardLibraries(ctx context.Context, username, playHost string, selected []string, includeUnselected bool) ([]DashboardLibrary, error) {
	result := []DashboardLibrary{}
	if len(selected) == 0 && !includeUnselected {
		return result, nil
	}
	libraries, err := client.SyncLibraries(ctx, username)
	if err != nil {
		return nil, err
	}
	base := *client.endpoint
	if client.kind != "plex" {
		base.Path = strings.TrimSuffix(base.Path, "/System/Info")
		if client.kind == "emby" {
			base.Path = strings.TrimSuffix(base.Path, "/emby")
		}
	}
	if playHost == "" {
		playHost = base.String()
	}
	if !strings.Contains(playHost, "://") {
		playHost = "http://" + playHost
	}
	play, err := url.Parse(playHost)
	if err != nil || play.User != nil || play.Hostname() == "" || play.RawQuery != "" || play.Fragment != "" || play.Scheme != "https" && play.Scheme != "http" {
		return nil, ErrConfiguration
	}
	root := strings.TrimRight(play.String(), "/")
	serverID := ""
	for _, lib := range libraries {
		if !slices.Contains(selected, lib.ID) {
			if includeUnselected {
				result = append(result, DashboardLibrary{SyncLibrary: lib, Images: []string{}})
			}
			continue
		}
		card := DashboardLibrary{SyncLibrary: lib, Images: []string{}}
		if client.kind == "plex" {
			if serverID == "" {
				raw, e := client.plexGET(ctx, "/", nil)
				if e != nil {
					return nil, e
				}
				serverID, e = parsePlexMachineID(raw)
				if e != nil {
					return nil, e
				}
			}
			entry := root + "/web/index.html"
			if strings.EqualFold(play.Hostname(), "app.plex.tv") {
				entry = root + "/desktop/"
			}
			card.Link = entry + "#!/media/" + url.PathEscape(serverID) + "/com.plexapp.plugins.library?source=" + url.QueryEscape(lib.ID)
			card.Images = client.dashboardPosters(ctx, lib)
		} else {
			image := base
			image.Path = strings.TrimRight(base.Path, "/") + "/Items/" + lib.ID + "/Images/Primary"
			card.Images = append(card.Images, image.String())
			if client.kind == "emby" {
				if serverID == "" {
					var info struct{ ID string }
					if e := client.readJSON(ctx, client.endpoint.String(), &info); e != nil || info.ID == "" {
						return nil, ErrResponse
					}
					serverID = info.ID
				}
				card.Link = root + "/web/index.html#!/videos?serverId=" + url.QueryEscape(serverID) + "&parentId=" + url.QueryEscape(lib.ID)
			} else {
				view := "movies"
				if lib.Type == "show" {
					view = "tv"
				}
				card.Link = root + "/web/index.html#!/" + view + ".html?topParentId=" + url.QueryEscape(lib.ID)
			}
		}
		result = append(result, card)
	}
	return result, nil
}

func (client *Client) dashboardPosters(ctx context.Context, lib SyncLibrary) []string {
	images := []string{}
	kind := "1"
	if lib.Type == "show" {
		kind = "2"
	}
	var previous []plexLibraryMetadata
	for offset := 0; len(images) < 4 && ctx.Err() == nil; offset += 4 {
		raw, err := client.plexGET(ctx, "/hubs/home/recentlyAdded", url.Values{"type": {kind}, "sectionID": {lib.ID}, "X-Plex-Container-Size": {"4"}, "X-Plex-Container-Start": {strconv.Itoa(offset)}})
		if err != nil {
			break
		}
		items, err := parsePlexLibraryMetadata(raw)
		if err != nil || slices.Equal(items, previous) {
			break
		}
		previous = items
		for _, it := range items {
			path := it.Thumb
			if it.Type == "episode" {
				path = it.ParentThumb
			}
			if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
				continue
			}
			image := *client.endpoint
			image.Path = strings.TrimRight(image.Path, "/") + path
			if !slices.Contains(images, image.String()) {
				images = append(images, image.String())
				if len(images) == 4 {
					break
				}
			}
		}
		if len(items) < 4 {
			break
		}
	}
	return images
}
