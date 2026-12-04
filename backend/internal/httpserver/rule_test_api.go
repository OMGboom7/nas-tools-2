package httpserver

import (
	"context"
	"errors"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/filterconfig"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
	"github.com/0xforee/nas-tools/backend/internal/wordconfig"
)

type ruleTestAPI struct {
	filters *filterconfig.Store
	words   *wordconfig.Store
}

func (api ruleTestAPI) testRule(ctx context.Context, form url.Values) (map[string]any, *recognitionFailure) {
	if api.filters == nil || api.words == nil {
		return nil, &recognitionFailure{503, "native rule test is unavailable"}
	}
	title, subtitle := form.Get("title"), form.Get("subtitle")
	if strings.TrimSpace(title) == "" {
		return map[string]any{"code": -1}, nil
	}
	if len(title) > 64<<10 || len(subtitle) > 64<<10 {
		return nil, &recognitionFailure{400, "rule test input too large"}
	}
	size := 0.0
	var err error
	if raw := form.Get("size"); raw != "" {
		size, err = strconv.ParseFloat(raw, 64)
		if err != nil || size < 0 || math.IsNaN(size) || math.IsInf(size, 0) || size > 1e9 {
			return nil, &recognitionFailure{400, "invalid size"}
		}
	}
	group := int64(0)
	if raw := strings.TrimSpace(form.Get("rulegroup")); raw != "" {
		group, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || group < -1 {
			return nil, &recognitionFailure{400, "invalid rule group"}
		}
	}
	_, words, err := api.words.List(ctx)
	if err != nil {
		return nil, &recognitionFailure{500, "custom words are unavailable"}
	}
	processed, err := wordconfig.ProcessWords(ctx, title, words)
	if err != nil {
		return nil, &recognitionFailure{500, "custom words are unavailable"}
	}
	processedSubtitle, err := wordconfig.ProcessWords(ctx, subtitle, words)
	if err != nil {
		return nil, &recognitionFailure{500, "custom words are unavailable"}
	}
	episodes, err := mediameta.Episodes(processed.Title, processedSubtitle.Title)
	if err != nil {
		return nil, &recognitionFailure{400, "invalid episode metadata"}
	}
	result, err := api.filters.Match(ctx, group, filterconfig.TorrentMetadata{Title: processed.Title, Subtitle: processedSubtitle.Title, SizeBytes: size * (1 << 30), Movie: !episodes.TV, Episodes: episodes.Count})
	if err != nil {
		status := 500
		if errors.Is(err, filterconfig.ErrNotFound) {
			status = 404
		}
		if errors.Is(err, filterconfig.ErrInvalidRule) {
			status = 422
		}
		return nil, &recognitionFailure{status, "rule test failed"}
	}
	message, order := "未匹配", 0
	if result.Matched {
		message = "匹配"
		if result.Order != 0 {
			order = 100 - result.Order
		}
	}
	return map[string]any{"code": 0, "flag": result.Matched, "text": message, "order": order}, nil
}
