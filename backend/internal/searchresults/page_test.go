package searchresults

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSavedPageUsesOriginalSubscriptionRulesAndSelectedLibrary(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(f.path, []byte("media: {media_server: jellyfin}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO RSS_MOVIES (ID,NAME,YEAR,TMDBID) VALUES
 (1,'different title','2001','23'),(2,'conflict','2025','912'),(3,'fallback','2024',''),(4,'fallback','2025',NULL);
 INSERT INTO RSS_TVS (ID,NAME,YEAR,TMDBID,SEASON) VALUES (8,'Show','1999','71','S02'),(9,'Show','2025','72','S01')`); err != nil {
		t.Fatal(err)
	}
	lib, err := sql.Open("sqlite", filepath.Join(filepath.Dir(f.path), "media.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()
	if _, err := lib.Exec(`INSERT INTO MEDIASYNC_ITEMS (SERVER,TMDBID,ITEM_ID,TITLE,YEAR,JSON) VALUES
 ('jellyfin','23','already subscribed','direct','2025',NULL),
 ('jellyfin','24','local movie','conflict','2025',NULL),
 ('emby','25','other server','missing','2025',NULL),
 ('jellyfin','27','series','present','2025','[{"season_num":1,"episode_num":5}]'),
 ('jellyfin','28','series2','other season','2025','[{"season_num":2,"episode_num":1}]')`); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		title, kind, id string
		fav, rss        any
	}{
		{"unidentified", "MOV", "", float64(0), nil},
		{"direct", "MOV", "23", "1", float64(1)},
		{"conflict", "MOV", "24", "2", nil},
		{"fallback", "MOV", "26", "1", float64(4)},
		{"missing", "MOV", "25", "0", ""},
		{"Show S02", "ANI", "DB:fake", "1", float64(8)},
		{"present", "TV", "27", "2", ""},
		{"other season", "TV", "28", "0", ""},
	}
	rows := []row{}
	for _, c := range cases {
		r := example(c.title)
		r["YEAR"] = "2025"
		r["TYPE"] = c.kind
		r["TMDBID"] = c.id
		rows = append(rows, r)
	}
	rows = append(rows, rows[1])
	f.call(t, "replace", row{"rows": rows})
	page := f.call(t, "page", row{})
	var value struct {
		Code   int
		Total  int
		Result map[string]row
	}
	if json.Unmarshal(page, &value) != nil || value.Code != 0 || value.Total != len(rows) || len(value.Result) != len(cases) {
		t.Fatal(string(page))
	}
	prev := -1
	for _, c := range cases {
		key := c.title + " (2025)"
		header := value.Result[key]
		if header["fav"] != c.fav || header["rssid"] != c.rss {
			t.Errorf("%s: fav %v, rssid %#v", key, header["fav"], header["rssid"])
		}
		idx := bytes.Index(page, []byte(`"`+key+`":`))
		if idx <= prev {
			t.Fatal("group order", key)
		}
		prev = idx
	}
	q := mediaQuery{Movie: true, Title: "conflict", ID: "24", Year: "2025"}
	b := f.call(t, "states", row{"queries": []mediaQuery{q, {Title: "Show S02", ID: "BG:other", Year: "2025"}, q}})
	var states []mediaState
	if json.Unmarshal(b, &states) != nil || len(states) != 3 || !reflect.DeepEqual(states[0], states[2]) || states[0].Favorite != "2" || *states[0].ItemID != "local movie" || states[1].Subscription != float64(8) {
		t.Fatal(string(b))
	}
}

func TestSavedPageOnlyOpensLibraryWhenNeeded(t *testing.T) {
	f := newFixture(t)
	if err := os.Rename(filepath.Join(filepath.Dir(f.path), "media.db"), filepath.Join(filepath.Dir(f.path), "elsewhere.db")); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(f.call(t, "page", row{}), []byte(`"result":{}`)) {
		t.Fatal("empty results")
	}
	if _, err := f.db.Exec("INSERT INTO SEARCH_RESULT_INFO (ID,TITLE,TYPE,TMDBID) VALUES(1,'cached','MOV','123'); INSERT INTO RSS_MOVIES (ID,TMDBID) VALUES(2,'123')"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(f.call(t, "page", row{}), []byte(`"rssid":2`)) {
		t.Fatal("subscription should take priority")
	}
	if _, err := f.db.Exec("DELETE FROM RSS_MOVIES"); err != nil {
		t.Fatal(err)
	}
	if _, err := SavedPage(t.Context(), f.path); err == nil {
		t.Fatal("served unknown library status as absence")
	}
}
