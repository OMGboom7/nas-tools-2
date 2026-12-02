package httpserver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/movielike"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

func TestClassicTargetSelectionAndFormatting(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "other", "movies")
	second := filepath.Join(root, "nas", "movies")
	tv := filepath.Join(root, "series")
	missing := filepath.Join(root, "missing")
	media := map[string]any{"movie_path": []string{first, second}, "unknown_path": []string{"/other", second}, "tv_path": tv}
	for _, tc := range []struct{ kind, source, want string }{{"movie", filepath.Join(root, "nas", "download"), second}, {"movie", filepath.Join(root, "other2"), first}, {"unknown", filepath.Join(root, "nas", "incoming"), second}, {"anime", "", tv}} {
		got, err := classicLibraryRoot(media, classicTargetQuery{Kind: tc.kind, Source: tc.source})
		if err != nil || got != tc.want {
			t.Fatalf("%+v: %s %v", tc, got, err)
		}
	}
	media["movie_path"] = []string{missing, root}
	got, err := classicLibraryRoot(media, classicTargetQuery{Kind: "movie", Size: 1})
	if err != nil || got != root {
		t.Fatal(got, err)
	}
	media["tv_name_format"] = "{decade_long}/{title}/{season:0>2}/{rating:.1f}-{tmdbid:05d}-{rating_short:03d}-{part}.{season_episode}"
	values, err := classicNamingValues(media, map[string]any{"title": "\u3000Title/：~？", "rating": json.Number("8.26"), "tmdbid": json.Number("32"), "season": "1", "year": "2023", "season_episode": "S01E05", "original_name": ".ignore", "rev_name": "Episode.05.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	names, err := classicNames(media, classicTargetQuery{Kind: "anime"}, values)
	if err != nil || !reflect.DeepEqual(names, []string{"2020-2029", "Title：", "01", "8.3-00032-008.S01E05"}) {
		t.Fatal(names, err)
	}
	if values["original_name"] != ".ignore" || values["rev_name"] != "Episode.05" {
		t.Fatal(values)
	}
	for _, format := range []string{"../folder/{title}", "{title}/../{name}", "{title}/{part}", "{title}/Season/{releaseGroup}"} {
		media["tv_name_format"] = format
		values["releaseGroup"] = "../outside"
		if _, err := classicNames(media, classicTargetQuery{Kind: "tv"}, values); err == nil {
			t.Fatal("accepted", format)
		}
	}
}

func TestClassicTargetCommandExistingMovieAndSeason(t *testing.T) {
	work := t.TempDir()
	conf := filepath.Join(work, "config.yaml")
	library := filepath.Join(work, "library")
	body, _ := json.Marshal(map[string]any{"media": map[string]any{"movie_path": library, "tv_path": library}})
	if err := os.WriteFile(conf, body, 0600); err != nil {
		t.Fatal(err)
	}
	settings, err := systemconfig.Open(filepath.Join(work, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(t.Context(), movielike.ConfigKey, `{"dir_name":"已收藏"}`); err != nil {
		t.Fatal(err)
	}
	settings.Close()
	q := classicTargetQuery{Action: "lookup", Kind: "movie", Root: library, Category: "剧情", Categorized: true, Fields: map[string]any{"title": "Film", "year": "2024", "videoFormat": "1080p"}}
	run := func(q classicTargetQuery, out any) error {
		raw, _ := json.Marshal(q)
		var b bytes.Buffer
		if err := ClassicTargetCommand(t.Context(), conf, bytes.NewReader(raw), &b); err != nil {
			return err
		}
		return json.Unmarshal(b.Bytes(), out)
	}
	dir := filepath.Join(library, "已收藏", "Film (2024)")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, ext := range []string{".mkv", ".mp4"} {
		if err := os.WriteFile(filepath.Join(dir, "Film (2024) - 1080p"+ext), []byte("fixture"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	var target classicTarget
	if err := run(q, &target); err != nil || !target.DirectoryExists || !target.FileExists || target.File != filepath.Join(dir, "Film (2024) - 1080p.mp4") {
		t.Fatal(target, err)
	}
	q.Action = "directory"
	if err := run(q, &target); err != nil || target.Directory != filepath.Join(library, "剧情", "Film (2024)") || target.File != "" || target.DirectoryExists {
		t.Fatal(target, err)
	}
	q.Kind, q.Action = "tv", "lookup"
	q.HasSeason = true
	q.Fields["season"] = "0"
	if err := run(q, &target); err != nil || target.Directory != filepath.Join(library, "剧情", "Film (2024)", "Season 0") || target.File != "" {
		t.Fatal(target, err)
	}
	q.HasEpisode = true
	q.Fields["season_episode"] = "S00E01"
	q.Fields["episode"] = "1"
	if err := run(q, &target); err != nil || target.File != filepath.Join(target.Directory, "Film - S00E01 - 第 1 集") {
		t.Fatal(target, err)
	}
	q.HasSeason = false
	if err := run(q, &target); err != nil || target.Directory != "" || target.File != "" {
		t.Fatal(target, err)
	}
	q.Action = "contains"
	for _, path := range []string{library, dir, library + "2"} {
		q.Source = path
		var got bool
		if err := run(q, &got); err != nil || got != (path != library+"2") {
			t.Fatal(path, got, err)
		}
	}
	q.Action = "directory"
	q.Category = ".."
	if err := run(q, &target); err == nil {
		t.Fatal("accepted parent category")
	}
	if err := os.Symlink(work, filepath.Join(library, "alias")); err != nil {
		t.Fatal(err)
	}
	q.Category = "alias"
	if err := run(q, &target); err == nil {
		t.Fatal("followed link outside library")
	}
}

func TestClassicTargetReadsOnlyNamingTitlesInUse(t *testing.T) {
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	var requests []string
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests = append(requests, r.URL.Path+"?"+r.URL.Query().Get("language"))
		body := `{"id":17,"name":"English /Title"}`
		if strings.HasSuffix(r.URL.Path, "/season/0") {
			body = `{"id":101,"season_number":0,"show_id":17,"episodes":[{"episode_number":1,"name":"First"},{"episode_number":2,"name":"Episode: Two"}]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})
	media := map[string]any{"tv_name_format": "{title}/Season {season}/{en_title} - {episode_title}"}
	settings := map[string]any{"app": map[string]any{"rmt_tmdbkey": "fixture-key", "tmdb_domain": "fixture.invalid"}, "media": media}
	q := classicTargetQuery{Action: "directory", Kind: "anime", HasEpisode: true, BeginEpisode: 2}
	fields := map[string]any{"tmdbid": "17", "season": "0"}
	classicTranslatedTitles(t.Context(), settings, q, fields)
	if len(requests) != 0 {
		t.Fatal(requests)
	}
	q.Action = "lookup"
	classicTranslatedTitles(t.Context(), settings, q, fields)
	if fields["en_title"] != "English Title" || fields["episode_title"] != "Episode： Two" || !reflect.DeepEqual(requests, []string{"/3/tv/17?en", "/3/tv/17/season/0?zh"}) {
		t.Fatal(fields, requests)
	}
	requests = nil
	media["tv_name_format"] = "{title}/Season {season}/{{en_title}}-{{episode_title}}"
	classicTranslatedTitles(t.Context(), settings, q, fields)
	if len(requests) != 0 {
		t.Fatal(requests)
	}
}
