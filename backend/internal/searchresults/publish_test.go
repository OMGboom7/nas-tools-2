package searchresults

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestPublishRankedClassicResults(t *testing.T) {
	f := newFixture(t)
	first := Candidate{Kind: "电视剧", Original: "Same.S00E03", Title: "A", Year: 2026, Season: 0, Episode: 3, EndEpisode: 4,
		Size: 1024, Seeders: 12, SiteOrder: "01", ResourceOrder: 7, Vote: 0.0, Enclosure: "magnet:?xt=fixture-1",
		TMDBID: json.Number("9007199254740993"), DownloadFactor: 0.0, Pixels: "2160p"}
	tied, other := first, first
	tied.Enclosure = "magnet:?xt=fixture-2"
	other.Kind, other.Title, other.ResourceOrder = "电影", "中", 6
	input := []Candidate{other, first, tied}
	query := Publication{Mode: "web", Identified: true, Candidates: input}
	order, err := Publish(t.Context(), f.path, query)
	if err != nil || !reflect.DeepEqual(order, []int{1, 2, 0}) {
		t.Fatal(order, err)
	}
	read := func() []row {
		var rows []row
		if err := json.Unmarshal(f.call(t, "list", row{}), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	rows := read()
	for k, v := range (row{"ES_STRING": "S00 E03-E04", "SEASON": "S00", "VOTE": "0", "SIZE": "1.0K", "TMDBID": "9007199254740993", "TYPE": "TV", "ENCLOSURE": first.Enclosure}) {
		if rows[0][k] != v {
			t.Fatalf("%s: %v, want %v", k, rows[0][k], v)
		}
	}
	if rows[1]["ENCLOSURE"] != tied.Enclosure || rows[2]["ES_STRING"] != "" || rows[2]["TYPE"] != "MOV" {
		t.Fatal(rows)
	}
	query.Mode = "message"
	if got := string(f.call(t, "publish", query)); got != "[0,1,2]\n" {
		t.Fatal(got)
	}
	if len(f.call(t, "get", row{"id": 1})) != 3 {
		t.Fatal("stale result survived replacement")
	}
	title := "未识别"
	query.Mode, query.Title, query.Identified = "append", &title, false
	query.Candidates = []Candidate{tied}
	f.call(t, "publish", query)
	rows = read()
	if len(rows) != 4 || rows[0]["TITLE"] != "中" || rows[3]["TITLE"] != title || rows[3]["YEAR"] != "" || rows[3]["TYPE"] != "" || rows[3]["ES_STRING"] != "" || rows[3]["ENCLOSURE"] != tied.Enclosure {
		t.Fatal(rows)
	}
}

func TestPublishFailuresPreserveSavedResults(t *testing.T) {
	f := newFixture(t)
	original := Candidate{Kind: "动漫", Original: "show", Episode: 5}
	q := Publication{Mode: "replace", Identified: true, Candidates: []Candidate{original}}
	f.call(t, "publish", q)
	saved := f.call(t, "list", row{})
	if !bytes.Contains(saved, []byte(`"ES_STRING":"S01 E05"`)) {
		t.Fatal(string(saved))
	}
	for _, input := range []string{
		`{"mode":"web","candidates":null}`,
		`{"mode":"web","candidates":[{}]}`,
		`{"mode":"web","candidates":[{"kind":"电视剧"},{"kind":"电视剧","resource_pix":[]}]} `,
		`{"mode":"message","candidates":[{"kind":"电影","size":-1}]}`,
		`{"mode":"invalid","candidates":[]}`,
	} {
		if Command(t.Context(), f.path, "publish", strings.NewReader(input), io.Discard) == nil || !bytes.Equal(saved, f.call(t, "list", row{})) {
			t.Fatal(input)
		}
	}
	q.Mode = "web"
	q.Candidates = []Candidate{}
	if string(f.call(t, "publish", q)) != "[]\n" || string(f.call(t, "list", row{})) != "[]\n" {
		t.Fatal("empty snapshot not committed")
	}
}
