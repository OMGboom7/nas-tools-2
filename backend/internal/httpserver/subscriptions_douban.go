package httpserver

import (
	"context"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/douban"
)

func (service subscriptionService) fetchNativeDoubanIdentity(ctx context.Context, rawID, kind string) (original, localized, year string, err error) {
	mediaKind := "movie"
	if kind == "TV" {
		mediaKind = "tv"
	}
	subject, err := service.classicDoubanSubject(ctx, rawID, mediaKind)
	return subject.Original, subject.Title, subject.Year, err
}

// A classic selector with no declared kind tries the film catalogue first.
func (service subscriptionService) classicDoubanSubject(ctx context.Context, rawID, kind string) (douban.Subject, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(rawID), 10, 64)
	if err != nil || id <= 0 || service.client == nil {
		return douban.Subject{}, errInvalidSubscriptionSelector
	}
	client := douban.Client{Transport: service.client.Transport}
	key := strconv.FormatInt(id, 10)
	if kind != "" {
		if kind != "movie" {
			kind = "tv"
		}
		return client.Subject(ctx, kind, key)
	}
	subject, err := client.Subject(ctx, "movie", key)
	if err != nil && ctx.Err() == nil {
		return client.Subject(ctx, "tv", key)
	}
	return subject, err
}
