package httpserver

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/database"
	"github.com/0xforee/nas-tools/backend/internal/organization"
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

func TestClassicRemoteEditionReplacement(t *testing.T) {
	if _, err := exec.LookPath("rclone"); err != nil {
		t.Skip("requires rclone local storage")
	}
	dir := t.TempDir()
	if err := database.PrepareNativeUserDatabase(filepath.Join(dir, "user.db")); err != nil {
		t.Fatal(err)
	}
	rc := filepath.Join(dir, "rclone.conf")
	if err := os.WriteFile(rc, []byte("[NASTOOL]\ntype = local\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RCLONE_CONFIG", rc)
	conf := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(conf, []byte("media: {filesize_cover: true, movie_name_format: '{title}/{title}'}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(dir, "release")
	library := filepath.Join(dir, "remote")
	edition := filepath.Join(library, "Fixture")
	for _, p := range []string{in, edition} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.Join(in, "Incoming.mkv")
	sub := filepath.Join(in, "Incoming.chs.srt")
	old := filepath.Join(edition, "Fixture.mp4")
	target := filepath.Join(edition, "Fixture.mkv")
	put := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(path, data string) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil || string(b) != data {
			t.Fatal(path, string(b), err)
		}
	}
	put(src, "longer new edition")
	put(sub, "subtitle")
	put(old, "first")
	q := classicTargetQuery{Action: "placement", Kind: "movie", Mode: "rclone", Remote: true, Root: library, Source: src, Fields: map[string]any{"title": "Fixture"}}
	plan := func() classicPlacementPlan {
		t.Helper()
		raw, _ := json.Marshal(q)
		var out bytes.Buffer
		if err := ClassicTargetCommand(t.Context(), conf, bytes.NewReader(raw), &out); err != nil {
			t.Fatal(err)
		}
		var p classicPlacementPlan
		if err := json.Unmarshal(out.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	install := func(p classicPlacementPlan) int {
		t.Helper()
		raw, _ := json.Marshal(map[string]string{"mode": q.Mode, "source": src, "target": p.Target, "previous": p.Previous, "revision": p.Revision, "sourceRevision": p.SourceRevision})
		var out bytes.Buffer
		if err := organization.ClassicInstallCommand(t.Context(), conf, bytes.NewReader(raw), &out); err != nil {
			t.Fatal(err)
		}
		var r struct {
			Code    int
			Message string
		}
		if err := json.Unmarshal(out.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		if r.Code != 0 {
			t.Log(r.Message)
		}
		return r.Code
	}
	p := plan()
	if p.Action != "replace" || p.Previous != old || p.Target != target || len(p.Revision) != 64 {
		t.Fatal(p)
	}
	put(old, "other")
	if install(p) == 0 {
		t.Fatal("stale replacement succeeded")
	}
	check(old, "other")
	check(sub, "subtitle")
	check(src, "longer new edition")
	if install(plan()) != 0 {
		t.Fatal("different-extension replacement failed")
	}
	check(target, "longer new edition")
	check(filepath.Join(edition, "Fixture.chs.srt"), "subtitle")
	for _, p := range []string{src, sub, old} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal(p, err)
		}
	}
	put(src, "short")
	if p = plan(); p.Action != "existing-file" {
		t.Fatal(p)
	}
	q.Manual = true
	q.Mode = "rclonecopy"
	if install(plan()) != 0 {
		t.Fatal("same-name replacement failed")
	}
	check(target, "short")
	check(src, "short")
	files, err := os.ReadDir(edition)
	if err != nil || len(files) != 2 {
		t.Fatal(files, err)
	}
}
