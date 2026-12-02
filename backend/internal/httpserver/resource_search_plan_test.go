package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestResourceSearchPlanCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("laboratory:\n  search_en_title: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, input, want string }{
		{"quick and encoded REST filters", `{"keyword":{"title":"Show","episode":3,"year":"2025"},"filters":"{\"site\":[2],\"rule\":9007199254740993}"}`, `{"names":["Show"],"filters":{"season":null,"episode":3,"year":"2025","site":[2],"rule":9007199254740993},"season":null,"episode":null}`},
		{"user range and filter overrides", `{"keyword":{"season":2,"episode":5},"media":{"title":"后备","chinese":"中文","language":"en","original":"Original","year":2020,"kind":"电视剧","season":1,"endSeason":3,"episode":4,"endEpisode":6},"filters":{"year":null}}`, `{"names":["Original","中文"],"filters":{"type":"电视剧","season":[2,3],"episode":[5,6],"year":null},"season":2,"episode":5}`},
		{"custom search list with seed override", `{"targeted":true,"sites":["Index"],"media":{"id":"49","keyword":["one","two"],"episode":4,"kind":"电视剧"},"filters":{"seeders":false}}`, `{"names":[["one","two"]],"filters":{"type":"电视剧","season":[1],"episode":[4],"year":null,"site":["Index"],"seeders":false},"season":null,"episode":4}`},
		{"specials and equal names", `{"media":{"title":"同名","english":"同名","kind":"电视剧","season":0}}`, `{"names":["同名"],"filters":{"type":"电视剧","season":[0],"episode":[],"year":null},"season":0,"episode":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := ResourceSearchPlanCommand(context.Background(), path, strings.NewReader(tc.input), &out)
			if err != nil {
				t.Fatal(err)
			}
			decode := func(s string) any {
				d := json.NewDecoder(strings.NewReader(s))
				d.UseNumber()
				var value any
				if err := d.Decode(&value); err != nil {
					t.Fatal(err)
				}
				return value
			}
			if !reflect.DeepEqual(decode(out.String()), decode(tc.want)) {
				t.Fatal(out.String())
			}
		})
	}
	for _, input := range []string{`{"keyword":{"title":"a"},"filters":"["}`, `{"keyword":{"title":"a"},"filters":"{} {}"}`, `{"targeted":true}`, `{"media":{"season":1,"endSeason":9223372036854775807}}`} {
		var out bytes.Buffer
		if ResourceSearchPlanCommand(context.Background(), path, strings.NewReader(input), &out) == nil || out.Len() != 0 {
			t.Fatalf("accepted invalid query %s", input)
		}
	}
}

func TestResourceSearchTranslatedTitles(t *testing.T) {
	m := resourceSearchIdentity{ID: "00045", Kind: "电视剧", Title: "本地名"}
	for _, unavailable := range []bool{false, true} {
		calls := 0
		lookup := func(_ context.Context, _ map[string]any, q tmdbDetailQuery) (map[string]any, error) {
			calls++
			if q.Kind != "tv" || q.ID != "45" || q.Language != "en" || q.Localize {
				t.Fatal(q)
			}
			if unavailable {
				return nil, errors.New("offline")
			}
			return map[string]any{"title": "unused", "name": "English"}, nil
		}
		got, err := m.searchNames(context.Background(), false, nil, lookup)
		want := []any{"本地名", "English"}
		if unavailable {
			want = want[:1]
		}
		if err != nil || calls != 1 || !reflect.DeepEqual(got, want) {
			t.Fatal(got, calls, err)
		}
	}
}
