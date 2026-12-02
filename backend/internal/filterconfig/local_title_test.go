package filterconfig

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalTitleJaro(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want float64
	}{
		{"", "", 0}, {"相同", "相同", 1}, {"👩‍💻", "👩", 0}, {"a\u0301", "a", 0}, {"é", "e\u0301", 0},
		{"abcdef", "bcadef", 0.9444444444444445}, {"abcdef", "badcfe", 0.8333333333333334},
		{"abcdef", "aaaaab", 0.4444444444444444}, {"ab", "ba", 0},
	} {
		if got := jaro(tc.a, tc.b); got != tc.want {
			t.Errorf("%q and %q: %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestLocalTitleReleaseMatching(t *testing.T) {
	base := LocalTitleMatch{Target: LocalTitleTarget{Movie: true, ID: "12", Original: "abcdef", CatalogName: "abcdef", Year: "2024"}, Name: "abxyef", Release: "demo abxyef"}
	for _, tc := range []struct {
		name   string
		change func(*LocalTitleMatch)
		want   TitleDecision
	}{
		{"same film year", func(q *LocalTitleMatch) { q.Year = "2024" }, TitleDecision{Match: true}},
		{"wrong film year even with exact title", func(q *LocalTitleMatch) { q.Name, q.Year = "abcdef", "2023" }, TitleDecision{}},
		{"ambiguous needs lookup", func(q *LocalTitleMatch) {}, TitleDecision{Lookup: "abcdef"}},
		{"matched catalog ID at end of release", func(q *LocalTitleMatch) { q.Choices = []TitleChoice{{ID: "12", Title: "abxyef"}} }, TitleDecision{Match: true}},
		{"different catalog ID", func(q *LocalTitleMatch) { q.Choices = []TitleChoice{{ID: "13", Title: "abxyef"}} }, TitleDecision{}},
		{"tied catalog IDs", func(q *LocalTitleMatch) {
			q.Choices = []TitleChoice{{ID: "13", Title: "abxyef"}, {ID: "12", Name: "abxyef"}}
		}, TitleDecision{Match: true}},
		{"empty catalog", func(q *LocalTitleMatch) { q.Choices = []TitleChoice{} }, TitleDecision{}},
		{"longer release word", func(q *LocalTitleMatch) {
			q.Release = "abxyef2"
			q.Choices = []TitleChoice{{ID: "12", Title: "abxyef"}}
		}, TitleDecision{}},
		{"later standalone occurrence", func(q *LocalTitleMatch) {
			q.Release = "abxyef2.abxyef.1080p"
			q.Choices = []TitleChoice{{ID: "12", OriginalName: "abxyef"}}
		}, TitleDecision{Match: true}},
		{"low similarity without year", func(q *LocalTitleMatch) { q.Name = "aaaaab" }, TitleDecision{}},
		{"description match", func(q *LocalTitleMatch) { q.Description = "original abcdef" }, TitleDecision{Match: true}},
		{"TV special", func(q *LocalTitleMatch) {
			q.Target.Movie = false
			q.Target.Seasons = 2
			q.Target.AirDates = []string{"2021-05-20", "2023-07-01"}
			q.Year = "2023"
		}, TitleDecision{Match: true}},
		{"TV season out of range", func(q *LocalTitleMatch) {
			q.Target.Movie = false
			q.Target.Seasons = 2
			q.EndSeason = 3
			q.Name = "abcdef"
		}, TitleDecision{}},
		{"TV unmatched season year", func(q *LocalTitleMatch) {
			q.Target.Movie = false
			q.Target.AirDates = []string{"2021-01-01"}
			q.Year = "2024"
		}, TitleDecision{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := base
			tc.change(&q)
			if got := q.Decide(); got != tc.want {
				t.Fatalf("%+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestLocalTitleFilterStream(t *testing.T) {
	frame := `{"op":"localTitle","localTitle":{"target":{"movie":true,"aliases":[{"country":"JP","title":"日本版"},{"country":"US","title":"US Title"}]},"name":"片名","release":"US Title.2024"}}`
	var out bytes.Buffer
	if err := ServeResources(t.Context(), filepath.Join(t.TempDir(), "missing.yaml"), strings.NewReader(frame+"\n"+frame+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(&out)
	for range 2 {
		var decision TitleDecision
		if err := d.Decode(&decision); err != nil || !decision.Match {
			t.Fatal(err, decision)
		}
	}
}
