package httpserver

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/wordconfig"
)

// Exercise the same word processing and local metadata parser as a classic
// resource search. Report every difference before the migration gate fails.
func checkReleaseNameFields(t *testing.T, fields ...string) {
	t.Helper()
	raw, err := os.ReadFile("../mediameta/testdata/release_names.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Title, Subtitle string
		Target          map[string]string
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatal("invalid release corpus", err)
	}
	batch := new(classicSearchBatch)
	matched := 0
	for _, c := range cases {
		if t.Run(c.Title, func(t *testing.T) {
			meta, title, _, err := batch.parse(t.Context(), c.Title, c.Subtitle)
			if err != nil {
				t.Fatal(err)
			}
			row, _ := classicLocalTitle(c.Title, wordconfig.ProcessResult{Title: title}, meta)
			got := map[string]string{
				"type": text(row["type"]), "cn_name": text(row["cn_name"]), "en_name": text(row["en_name"]),
				"year": text(row["year"]), "part": text(row["part"]),
				"season":  classicOrdinalRange("S", row["season"].([]int)),
				"episode": classicOrdinalRange("E", row["episode"].([]int)),
				"restype": strings.TrimSpace(text(row["resource_type"]) + " " + text(row["resource_effect"])),
				"pix":     text(row["resource_pix"]), "video_codec": text(row["video_encode"]), "audio_codec": text(row["audio_encode"]),
			}
			if len(c.Target) != len(got) {
				t.Errorf("expected %d fields, compared %d", len(c.Target), len(got))
			}
			for field, want := range c.Target {
				if len(fields) != 0 && !slices.Contains(fields, field) {
					continue
				}
				if value, ok := got[field]; !ok || value != want {
					t.Errorf("%s = %q, want %q", field, value, want)
				}
			}
		}) {
			matched++
		}
	}
	t.Logf("%d/%d release names match on all selected fields", matched, len(cases))
}

func TestReleaseNameEpisodeParity(t *testing.T) {
	checkReleaseNameFields(t, "type", "season", "episode")
}

func TestReleaseNameAudioParity(t *testing.T) {
	checkReleaseNameFields(t, "audio_codec")
}

func TestReleaseNameVideoParity(t *testing.T) {
	checkReleaseNameFields(t, "video_codec")
}

func TestReleaseNameEditionAndPartParity(t *testing.T) {
	checkReleaseNameFields(t, "restype", "part")
}
