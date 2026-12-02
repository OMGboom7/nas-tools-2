package httpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/scraper"
)

func FanartImagesCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	return fanartImagesCommand(ctx, path, in, out, nil)
}

func fanartImagesCommand(ctx context.Context, path string, in io.Reader, out io.Writer, transport http.RoundTripper) error {
	var request struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	input := &io.LimitedReader{R: in, N: 4097}
	d := json.NewDecoder(input)
	d.DisallowUnknownFields()
	if d.Decode(&request) != nil || d.Decode(new(any)) != io.EOF || input.N == 0 {
		return scraper.ErrMetadata
	}
	snapshot, err := config.NewStore(path).Snapshot()
	if err != nil {
		return err
	}
	proxies := objectValue(objectValue(snapshot["app"])["proxies"])
	if text(proxies["https"]) != "" {
		transport, err = siteProxyTransport(transport, proxies, "https")
		if err != nil {
			return err
		}
		defer (&http.Client{Transport: transport}).CloseIdleConnections()
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	images, err := (scraper.Client{Transport: transport}).Fanart(ctx, request.Kind, request.ID)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(images)
}
