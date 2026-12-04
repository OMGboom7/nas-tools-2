package httpserver

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/rsstaskconfig"
)

func (api *rssRunAPI) fetchRunArticles(ctx context.Context, task rsstaskconfig.Task, configuration map[string]any) ([]rssPreviewArticle, *recognitionFailure) {
	fail := func(status int, message string) ([]rssPreviewArticle, *recognitionFailure) {
		return nil, &recognitionFailure{status, message}
	}
	addresses, parsers := rssStringList(task.Address), rssValueList(task.Parser)
	if len(addresses) == 0 || len(addresses) > 100 || len(addresses) != len(parsers) {
		return fail(422, "invalid RSS sources")
	}
	articles := []rssPreviewArticle{}
	for i, address := range addresses {
		items, failure := api.preview.sourceArticles(ctx, address, parsers[i], task.Note, configuration, i+1)
		if failure != nil {
			return nil, failure
		}
		articles = append(articles, items...)
		if len(articles) > 1000 {
			return fail(422, "RSS resource limit exceeded")
		}
	}
	return articles, nil
}

func (api rssPreviewAPI) sourceArticles(ctx context.Context, address string, selection any, note string, configuration map[string]any, index int) ([]rssPreviewArticle, *recognitionFailure) {
	parserID, err := strconv.ParseInt(strings.TrimSpace(text(selection)), 10, 64)
	if err != nil || parserID <= 0 {
		return nil, &recognitionFailure{422, "invalid RSS parser selection"}
	}
	parser, err := api.parsers.Get(ctx, parserID)
	if err != nil {
		return nil, &recognitionFailure{422, "RSS parser is unavailable"}
	}
	var format rssFormat
	if json.Unmarshal([]byte(parser.Format), &format) != nil || format.List == "" || len(format.Item) == 0 {
		return nil, &recognitionFailure{422, "invalid RSS parser format"}
	}
	body, err := api.fetch(ctx, address, parser.Params, note, configuration)
	if err != nil {
		return nil, &recognitionFailure{502, "RSS feed could not be retrieved"}
	}
	items, err := parseRSSPreview(body, parser.Type, format, index)
	if err != nil {
		return nil, &recognitionFailure{502, "RSS feed could not be parsed"}
	}
	return items, nil
}
