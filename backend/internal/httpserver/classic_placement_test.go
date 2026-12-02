package httpserver

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestClassicPlacementCommand(t *testing.T) {
	for _, tc := range []struct {
		name, old, kind, action string
		size                    int
		cover, manual, soft     bool
		disc, season, episode   bool
	}{
		{name: "new movie", action: "create"},
		{name: "cover disabled", old: ".mp4", size: 9, action: "existing-file"},
		{name: "larger", old: ".mp4", size: 9, cover: true, action: "replace"},
		{name: "equal", old: ".mp4", size: 8, cover: true, action: "existing-file"},
		{name: "smaller", old: ".mkv", size: 2, cover: true, action: "existing-file"},
		{name: "manual smaller", old: ".mkv", size: 2, manual: true, action: "replace"},
		{name: "manual softlink", old: ".mkv", size: 9, manual: true, soft: true, action: "existing-file"},
		{name: "two occupied slots", old: "both", size: 9, manual: true, action: "existing-file"},
		{name: "same source", old: "source", manual: true, action: "existing-file"},
		{name: "new disc", disc: true, action: "create"},
		{name: "existing empty disc folder", old: "folder", disc: true, manual: true, action: "existing-disc"},
		{name: "no season", kind: "tv", action: "missing-season"},
		{name: "no episode", kind: "tv", season: true, action: "missing-episode"},
		{name: "disc without episode", kind: "tv", season: true, disc: true, action: "create"},
		{name: "series episode", kind: "tv", season: true, episode: true, action: "create"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			lib := filepath.Join(root, "library")
			src := filepath.Join(root, "input.mkv")
			conf := filepath.Join(root, "config.yaml")
			data, _ := json.Marshal(map[string]any{"media": map[string]any{
				"filesize_cover": tc.cover, "movie_name_format": "{title}/{title}",
				"tv_name_format": "{title}/Season {season}/{title} {season_episode}",
			}})
			if err := os.WriteFile(conf, data, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(src, bytes.Repeat([]byte("S"), tc.size), 0600); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(lib, "Fixture")
			stem := filepath.Join(dir, "Fixture")
			if tc.old != "" {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				extensions := []string{tc.old}
				switch tc.old {
				case "both":
					extensions = []string{".mp4", ".mkv"}
				case "source":
					extensions = nil
					if err := os.Link(src, stem+".mkv"); err != nil {
						t.Fatal(err)
					}
				case "folder":
					extensions = nil
				}
				for _, ext := range extensions {
					if err := os.WriteFile(stem+ext, []byte("existing"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			kind := tc.kind
			if kind == "" {
				kind = "movie"
			}
			q := classicTargetQuery{Action: "placement", Root: lib, Kind: kind,
				Source: src, BluRay: tc.disc, HasSeason: tc.season, HasEpisode: tc.episode,
				Softlink: tc.soft, Manual: tc.manual,
				Fields: map[string]any{"title": "Fixture", "season": "1", "season_episode": "S01E02"}}
			request, _ := json.Marshal(q)
			var out bytes.Buffer
			if err := ClassicTargetCommand(t.Context(), conf, bytes.NewReader(request), &out); err != nil {
				t.Fatal(err)
			}
			var p classicPlacementPlan
			if err := json.Unmarshal(out.Bytes(), &p); err != nil || p.Action != tc.action || p.Extension != ".mkv" {
				t.Fatalf("plan %s, error %v", out.String(), err)
			}
			if p.Action == "replace" && (p.Previous != stem+tc.old || p.Stem != stem || p.Target != stem+".mkv") {
				t.Fatal(p)
			}
			if p.Action == "create" {
				if tc.disc && p.Target != p.Directory || !tc.disc && p.Target != p.Stem+p.Extension {
					t.Fatal(p)
				}
			}
			if tc.old == "" {
				if _, err := os.Stat(lib); !os.IsNotExist(err) {
					t.Fatal("planning must not create the library", err)
				}
			}
		})
	}
}
