package scraper

import (
	"context"
	"encoding/json"
	"net/url"
	"path"
	"strings"
	"unicode"
)

// FanartImages contains the first usable image in provider order for each role.
// Season zero is separate from artwork for all seasons.
type FanartImages struct {
	Images  map[string]string            `json:"images"`
	Seasons map[string]map[string]string `json:"seasons"`
}

var movieArtwork = map[string]string{"movieposter": "poster", "hdmovielogo": "logo", "moviebackground": "background", "moviedisc": "disc", "moviebanner": "banner", "moviethumb": "thumb"}
var showArtwork = map[string]string{"tvposter": "poster", "hdtvlogo": "logo", "showbackground": "background", "tvbanner": "banner", "tvthumb": "thumb", "hdclearart": "clearart"}
var seasonArtwork = map[string]string{"seasonposter": "poster", "seasonthumb": "thumb", "seasonbanner": "banner"}

func fanartAsset(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.User != nil || u.Host != "assets.fanart.tv" || u.Scheme != "https" && u.Scheme != "http" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(u.Path, "/fanart/") || path.Clean(u.Path) != u.Path || strings.ContainsAny(u.Path, "\\") || strings.Contains(u.EscapedPath(), "%") || strings.ContainsFunc(u.Path, unicode.IsControl) {
		return ""
	}
	u.Scheme = "https"
	return u.String()
}

// Fanart queries movie artwork by TMDB ID and series artwork by TVDB ID.
// The lookup also works when the caller has no TMDB key or media-server account.
func (c Client) Fanart(ctx context.Context, kind, id string) (FanartImages, error) {
	result := FanartImages{Images: map[string]string{}, Seasons: map[string]map[string]string{}}
	if !canonicalID(id) || kind != "movie" && kind != "tv" {
		return result, ErrMetadata
	}
	resource, identity, roles := "movies", "tmdb_id", movieArtwork
	if kind == "tv" {
		resource, identity, roles = "tv", "thetvdb_id", showArtwork
	}
	u := url.URL{Scheme: "https", Host: "webservice.fanart.tv", Path: "/v3/" + resource + "/" + id, RawQuery: url.Values{"api_key": {legacyFanartKey}}.Encode()}
	body, err := c.read(ctx, u.String(), 2<<20)
	if err != nil {
		return result, err
	}
	var payload map[string]json.RawMessage
	if json.Unmarshal(body, &payload) != nil || scalarID(payload[identity]) != id {
		return result, ErrMetadata
	}
	for key, raw := range payload {
		role := roles[key]
		seasonal := kind == "tv" && seasonArtwork[key] != ""
		if seasonal {
			role = seasonArtwork[key]
		}
		if role == "" {
			continue
		}
		var images []struct {
			URL    string          `json:"url"`
			Season json.RawMessage `json:"season"`
		}
		if json.Unmarshal(raw, &images) != nil {
			continue
		}
		for _, image := range images {
			address := fanartAsset(image.URL)
			if address == "" {
				continue
			}
			if !seasonal {
				result.Images[role] = address
				break
			}
			season := scalarID(image.Season)
			if season != "0" && !canonicalID(season) {
				continue
			}
			if result.Seasons[season] == nil {
				result.Seasons[season] = map[string]string{}
			}
			if result.Seasons[season][role] == "" {
				result.Seasons[season][role] = address
			}
		}
	}
	return result, nil
}

func scalarID(raw json.RawMessage) string {
	var value json.Number
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value.String()
}
