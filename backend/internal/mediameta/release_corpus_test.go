package mediameta

import (
	"encoding/json"
	"os"
	"testing"
)

func TestReleaseCorpusYearAndResolution(t *testing.T) {
	raw, err := os.ReadFile("testdata/release_names.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Title, Subtitle string
		Target          struct{ Year, Pix string }
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatal("empty or invalid release corpus", err)
	}
	for _, c := range cases {
		t.Run(c.Title, func(t *testing.T) {
			m, err := Parse(c.Title, c.Subtitle)
			if err != nil {
				t.Fatal(err)
			}
			if m.Year != c.Target.Year || m.Resolution != c.Target.Pix {
				t.Errorf("year/resolution = %q/%q, want %q/%q", m.Year, m.Resolution, c.Target.Year, c.Target.Pix)
			}
		})
	}
}
