package mediaserver

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDashboardLibraryLinksAndPlexPosterPagination(t *testing.T) {
	for _, kind := range []string{"plex", "jellyfin"} {
		t.Run(kind, func(t *testing.T) {
			pages := 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/library/sections":
					w.Write([]byte(`<MediaContainer size="2"><Directory key="1" title="电影库" type="movie"/><Directory key="2" title="剧集库" type="show"/></MediaContainer>`))
				case "/":
					w.Write([]byte(`<MediaContainer machineIdentifier="machine"/>`))
				case "/hubs/home/recentlyAdded":
					if r.URL.Query().Get("sectionID") != "2" || r.URL.Query().Get("type") != "2" {
						t.Error(r.URL)
					}
					pages++
					if r.URL.Query().Get("X-Plex-Container-Start") == "0" {
						w.Write([]byte(`<MediaContainer><Video key="a" type="episode" parentThumb="/season1"/><Video key="b" type="episode" parentThumb="/season1"/><Video key="c" type="episode" parentThumb="/season2"/><Video key="d" type="episode"/></MediaContainer>`))
					} else {
						w.Write([]byte(`{"MediaContainer":{"Metadata":[{"type":"show","thumb":"/show3"}]}}`))
					}
				case "/Users":
					w.Write([]byte(`[{"Id":"user","Name":"user"}]`))
				case "/Users/user/Views":
					w.Write([]byte(`{"Items":[{"Id":"1","Name":"电影库","CollectionType":"movies"},{"Id":"2","Name":"剧集库","CollectionType":"tvshows"}],"TotalRecordCount":2}`))
				default:
					t.Error(r.URL.Path)
				}
			}))
			defer s.Close()
			c, err := New(kind, s.URL, "secret", nil)
			if err != nil {
				t.Fatal(err)
			}
			cards, err := c.DashboardLibraries(t.Context(), "user", "https://play.test", []string{"2"}, true)
			if err != nil || len(cards) != 2 || cards[0].ID != "1" || len(cards[0].Images) != 0 || cards[1].ID != "2" {
				t.Fatal(cards, err)
			}
			lib := cards[1]
			if kind == "plex" {
				if pages != 2 || len(lib.Images) != 3 || lib.Images[2] != s.URL+"/show3" || lib.Link != "https://play.test/web/index.html#!/media/machine/com.plexapp.plugins.library?source=2" {
					t.Fatal(cards, pages)
				}
			} else if lib.Link != "https://play.test/web/index.html#!/tv.html?topParentId=2" || lib.Images[0] != s.URL+"/Items/2/Images/Primary" {
				t.Fatal(cards)
			}
		})
	}
}
