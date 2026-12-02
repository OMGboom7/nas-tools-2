package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/database"
	"github.com/0xforee/nas-tools/backend/internal/recognitioncache"
)

func TestClassicKeywordMediaAndSelectors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	dbPath := filepath.Join(dir, "user.db")
	if err := database.PrepareNativeUserDatabase(dbPath); err != nil {
		t.Fatal(err)
	}
	configureTMDBSeasonTest(t, dbPath)
	var paths []string
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/api/v2/movie/17":
			return nil, errors.New("not a movie")
		case "/api/v2/tv/17":
			return jsonResponse(r, `{"id":"17","type":"tv","original_title":"Absent","title":"星海","year":"2022"}`), nil
		case "/v0/subjects/18":
			return jsonResponse(r, `{"id":18,"name":"星海","date":"2022-01-01"}`), nil
		case "/3/search/tv":
			if r.URL.Query().Get("query") != "星海" {
				return jsonResponse(r, `{"results":[]}`), nil
			}
			return jsonResponse(r, `{"results":[{"id":21,"name":"星海","first_air_date":"2022-03-10"}]}`), nil
		case "/3/tv/21":
			if !strings.Contains(r.URL.Query().Get("append_to_response"), "credits") {
				t.Error("selector requires full details")
			}
			return jsonResponse(r, `{"id":21,"name":"星海","first_air_date":"2022-03-10","external_ids":{"imdb_id":"tt0101010"},"genres":[{"id":16}]}`), nil
		case "/3/search/movie":
			return jsonResponse(r, `{"results":[{"id":7,"title":"影片","release_date":"2020-02-03"}]}`), nil
		case "/3/movie/7":
			return jsonResponse(r, `{"id":7,"title":"影片","release_date":"2020-02-03"}`), nil
		default:
			t.Errorf("unexpected lookup %s", r.URL)
			return nil, errors.New("unexpected lookup")
		}
	})
	err := withMediaCatalog(path, func(api mediaTitleCatalog) error {
		api.service.client.Transport = transport
		check := func(kind, id, title, raw, wantID string) *classicKeywordMedia {
			t.Helper()
			media, err := api.keywordMedia(t.Context(), kind, id, title)
			if err != nil || media == nil || text(media.TMDB["id"]) != wantID || media.Original != raw {
				t.Fatalf("kind=%q id=%q title=%q media=%+v error=%v", kind, id, title, media, err)
			}
			return media
		}
		series := check("", "DB:17", "", "星海 2022", "21")
		if series.DoubanID != "17" || text(objectValue(series.TMDB["external_ids"])["imdb_id"]) != "tt0101010" || !slices.Equal(paths[:2], []string{"/api/v2/movie/17", "/api/v2/tv/17"}) {
			t.Fatal(series, paths)
		}
		_, err := recognitioncache.Run(t.Context(), dbPath, "rename", recognitioncache.Request{Key: "[电视剧]星海-2022-None", Title: "本地剧名"}, false)
		if err != nil {
			return err
		}
		series = check("movie", "BG:18", "", "星海 2022", "21")
		if series.DoubanID != "" || series.Title != "本地剧名" {
			t.Fatal(series)
		}
		series = check("", "21", "", "星海", "21")
		if series.Title != "星海" {
			t.Fatal(series)
		}
		check("", "", "影片 2020", "影片 2020", "7")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestClassicKeywordQuickDoesNotNeedConfigAndWaitCancels(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "config.yaml")
	var out bytes.Buffer
	if err := SearchTitlesCommand(t.Context(), path, "web-keyword", strings.NewReader(`{"content":"电视剧 星海 第二季 第三集 2022","quick":true,"id":"DB:17"}`), &out); err != nil {
		t.Fatal(err)
	}
	var result classicKeywordResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Media != nil || result.Keyword.Title != "星海" || result.Keyword.Year != "2022" || result.Keyword.Season == nil || *result.Keyword.Season != 2 || result.Keyword.Episode == nil || *result.Keyword.Episode != 3 {
		t.Fatal(out.String(), err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := SearchTitlesCommand(ctx, path, "media-selector", strings.NewReader(`{"id":"DB:17","wait":true}`), &out); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
