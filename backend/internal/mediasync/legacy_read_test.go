package mediasync

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLegacyMediaIndexBeforeGoSynchronization(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "media.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE MEDIASYNC_ITEMS(ID INTEGER PRIMARY KEY,SERVER TEXT,ITEM_ID TEXT,TITLE TEXT,YEAR TEXT,TMDBID TEXT,JSON TEXT);
	CREATE TABLE MEDIASYNC_STATISTICS(ID INTEGER PRIMARY KEY,SERVER TEXT,MOVIE_COUNT TEXT,TV_COUNT TEXT,UPDATE_TIME TEXT);
	INSERT INTO MEDIASYNC_STATISTICS VALUES(1,'plex','007',NULL,'2024-03-11 12:13:14');
	INSERT INTO MEDIASYNC_ITEMS VALUES
	(1,'plex','a','同名','2020','123','invalid'),
	(2,'plex','b','同名','2023','456','[{"season_num":0,"episode_num":2},{"season_num":1,"episode_num":3},{"season_num":5},{"season_num":2,"episode_num":"8"}]'),
	(3,'emby','different','同名','2023','456',NULL),
	(4,'plex','duplicate','另一部','2024','456','[]'),
	(5,'plex',NULL,'空 ID',NULL,NULL,NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	run := func(op, input, want string) {
		t.Helper()
		var out bytes.Buffer
		err := LegacyReadCommand(context.Background(), filepath.Join(root, "config.yaml"), op, strings.NewReader(input), &out)
		if err != nil || strings.TrimSpace(out.String()) != want {
			t.Fatal(input, out.String(), err)
		}
	}
	run("statistics", `{"server":"plex"}`, `{"movie_count":"007","tv_count":null,"time":"2024-03-11 12:13:14"}`)
	run("statistics", `{"server":"emby"}`, "{}")
	for _, tt := range []struct{ input, want string }{
		{`{"server":"plex","title":"同名","movie":true,"selections":[{}]}`, `["a"]`},
		{`{"server":"plex","title":"改名","tmdbid":"456","year":"2000","movie":true,"selections":[{}]}`, `["b"]`},
		{`{"server":"plex","title":"同名","tmdbid":"999","movie":true,"selections":[{}]}`, `[null]`},
		{`{"server":"plex","title":"同名","year":"2023","selections":[{},{"season":0,"episode":2},{"season":1,"episode":1},{"season":1,"episode":3},{"season":5},{"season":2,"episode":8}]}`, `["b","b",null,"b","b",null]`},
		{`{"server":"emby","title":"同名","tmdbid":"456","movie":true,"selections":[{}]}`, `["different"]`},
		{`{"server":"plex","title":"","tmdbid":"456","movie":true,"selections":[{}]}`, `[null]`},
		{`{"server":"plex","title":"空 ID","movie":true,"selections":[{}]}`, `[null]`},
	} {
		run("items", tt.input, tt.want)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("read changed existing database", err)
	}
	var out bytes.Buffer
	if err := LegacyReadCommand(context.Background(), filepath.Join(root, "config.yaml"), "items", strings.NewReader(`{"server":"plex","title":"同名","selections":[{}]}`), &out); err == nil || json.Valid(out.Bytes()) {
		t.Fatal("invalid episode JSON reported as valid lookup", out.String(), err)
	}
}
