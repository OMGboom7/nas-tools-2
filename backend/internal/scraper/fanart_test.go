package scraper

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestFanartCatalogPreservesRolesSeasonsAndProviderOrder(t *testing.T) {
	const base = "https://assets.fanart.tv/fanart/"
	for _, kind := range []string{"movie", "tv"} {
		t.Run(kind, func(t *testing.T) {
			roles, identity, resource := movieArtwork, "tmdb_id", "movies"
			if kind == "tv" {
				roles, identity, resource = showArtwork, "thetvdb_id", "tv"
			}
			payload := map[string]any{identity: 42}
			for key, role := range roles {
				payload[key] = []map[string]string{{"url": "https://unrelated.invalid/file"}, {"url": "http://assets.fanart.tv/fanart/" + role + ".jpg"}, {"url": base + "second.jpg"}}
			}
			for key, role := range seasonArtwork {
				payload[key] = []map[string]any{{"season": "all", "url": base + "any.jpg"}, {"season": 0, "url": base + "special/" + role + ".jpg"}, {"season": "1", "url": base + "one/" + role + ".jpg"}, {"season": "1", "url": base + "second.jpg"}}
			}
			b, _ := json.Marshal(payload)
			calls := 0
			c := Client{Key: "private-tmdb-key", Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != "GET" || r.URL.Host != "webservice.fanart.tv" || r.URL.Path != "/v3/"+resource+"/42" || r.URL.Query().Get("api_key") != legacyFanartKey || strings.Contains(r.URL.String(), "private-tmdb-key") || r.Header.Get("Authorization") != "" {
					t.Fatal("wrong artwork request")
				}
				return response(r, string(b)), nil
			})}
			got, err := c.Fanart(t.Context(), kind, "42")
			if err != nil || calls != 1 || len(got.Images) != len(roles) {
				t.Fatal(got, err, calls)
			}
			for _, role := range roles {
				if got.Images[role] != base+role+".jpg" {
					t.Error(role, got.Images)
				}
			}
			if kind == "movie" && len(got.Seasons) != 0 {
				t.Fatal(got.Seasons)
			}
			if kind == "tv" {
				if len(got.Seasons) != 2 {
					t.Fatal(got.Seasons)
				}
				for _, role := range seasonArtwork {
					if got.Seasons["0"][role] != base+"special/"+role+".jpg" || got.Seasons["1"][role] != base+"one/"+role+".jpg" {
						t.Fatal(got.Seasons)
					}
				}
			}
		})
	}
}

func TestFanartMissingIdentityAndInvalidValues(t *testing.T) {
	for _, id := range []string{"DB:42", "0", "42/extra", "01"} {
		c := Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			t.Fatal("invalid lookup contacted provider")
			return nil, nil
		})}
		if _, err := c.Fanart(t.Context(), "movie", id); err == nil {
			t.Fatal(id)
		}
	}
	for _, body := range []string{`{"tmdb_id":"43"}`, `{"thetvdb_id":"42"}`, `{}`, `null`, `[]`} {
		c := Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) { return response(r, body), nil })}
		if _, err := c.Fanart(t.Context(), "movie", "42"); err == nil {
			t.Fatal(body)
		}
	}
	c := Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return response(r, `{"tmdb_id":"42","movieposter":[],"moviethumb":"bad","hdmovielogo":[{"url":"https://assets.fanart.tv/fanart/../../elsewhere.png"}]}`), nil
	})}
	got, err := c.Fanart(t.Context(), "movie", "42")
	if err != nil || len(got.Images) != 0 {
		t.Fatal(got, err)
	}
}

func TestMovieScrapeReadsAllArtworkWithASingleLookup(t *testing.T) {
	c, _ := scraperClient(t)
	base := c.Transport
	lookups := 0
	c.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "webservice.fanart.tv" {
			return base.RoundTrip(r)
		}
		lookups++
		return response(r, `{"tmdb_id":"100","moviethumb":[{"url":"https://assets.fanart.tv/fanart/thumb.jpg"}],"hdmovielogo":[{"url":"https://assets.fanart.tv/fanart/logo.png"}]}`), nil
	})
	options, _, err := Parse(`{"scraper_pic":{"movie":{"backdrop":true,"logo":true,"thumb":true}}}`)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := c.Build(t.Context(), Input{Kind: "movie", ID: "100", Stem: "Movie"}, options, time.Now())
	if err != nil || lookups != 1 || len(plan.Warnings) != 0 || len(plan.Artifacts) != 3 {
		t.Fatal(plan, err, lookups)
	}
}
