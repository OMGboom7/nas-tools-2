package httpserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/mediameta"
)

func (service subscriptionService) serveCompatTVSeasons(response http.ResponseWriter, request *http.Request) {
	request.Body = http.MaxBytesReader(response, request.Body, 8<<10)
	if err := request.ParseForm(); err != nil {
		writeAPIError(response, http.StatusBadRequest, 400, "invalid season request")
		return
	}
	id := strings.TrimSpace(request.Form.Get("tmdbid"))
	if id == "" || len(id) > 64 {
		writeAPIError(response, http.StatusBadRequest, 400, "invalid media ID")
		return
	}
	if service.configStore == nil {
		writeAPIError(response, http.StatusServiceUnavailable, 503, "TMDB configuration is unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 20*time.Second)
	defer cancel()
	seasons, err := service.seasonOptions(ctx, id, request.Form.Get("title"))
	if err != nil {
		switch {
		case errors.Is(err, errInvalidSubscriptionSelector):
			writeAPIError(response, 400, 400, "invalid media ID")
		case errors.Is(err, errTVSeasonShowMissing):
			writeAPIError(response, 404, 404, "matching TV show was not found")
		default:
			writeAPIError(response, 502, 502, "TMDB TV seasons are unavailable")
		}
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"code": 0, "seasons": seasons})
}

var errTVSeasonShowMissing = errors.New("matching TV show was not found")

func (service subscriptionService) seasonOptions(ctx context.Context, id, title string) ([]tvSeasonOption, error) {
	if !validMediaPageID(id) {
		return nil, errInvalidSubscriptionSelector
	}
	if title != "" {
		meta, err := mediameta.Parse(title, "")
		if err != nil {
			return nil, err
		}
		if season := meta.Episodes.Season; season != nil && *season > 0 {
			return []tvSeasonOption{{Num: *season, Text: "第" + strconv.Itoa(*season) + "季"}}, nil
		}
	}
	if !numericTMDBID(id) {
		resolved, err := service.resolveNativeSubscriptionInput(ctx, subscriptionUpsertRequest{Type: "TV", MediaID: id})
		if err != nil {
			return nil, err
		}
		id = resolved.MediaID
		if !numericTMDBID(id) {
			return nil, errTVSeasonShowMissing
		}
	}
	canonical, _ := strconv.ParseInt(id, 10, 64)
	return service.fetchNativeTVSeasons(ctx, strconv.FormatInt(canonical, 10))
}

type tvSeasonOption struct {
	Text string `json:"text"`
	Num  int    `json:"num"`
}

func (service subscriptionService) fetchNativeTVSeasons(ctx context.Context, id string) ([]tvSeasonOption, error) {
	detail, err := fetchNativeTMDBDetails(ctx, service.configStore, service.client.Transport, "tv", id)
	if err != nil {
		return nil, err
	}
	return classicTVSeasons(detail), nil
}

func classicTVSeasons(detail tmdbMediaDetails) []tvSeasonOption {
	seasons := make([]tvSeasonOption, 0, len(detail.Seasons))
	for offset := len(detail.Seasons) - 1; offset >= 0; offset-- {
		number := detail.Seasons[offset].Number
		if number <= 0 {
			continue
		}
		seasons = append(seasons, tvSeasonOption{Text: "第" + mediameta.ChineseSeasonNumber(number) + "季", Num: number})
	}
	return seasons
}
