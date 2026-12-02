package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/subtitles"
)

func ClassicPluginCommand(ctx context.Context, path, command string, in io.Reader, out io.Writer) error {
	switch os.Getenv("NASTOOL_DISABLE_LEGACY") {
	case "", "false":
	default:
		return bus.ErrEventWebhook
	}
	input := &io.LimitedReader{R: in, N: bus.MaxEventWebhookPayload + (64 << 10)}
	d := json.NewDecoder(input)
	d.DisallowUnknownFields()
	var q interface {
		Deliver(context.Context, *sql.DB, http.RoundTripper) (string, error)
	}
	switch command {
	case "classic-webhook":
		q = new(bus.ClassicWebhook)
	case "classic-open-subtitles":
		q = newClassicOpenSubtitle(path)
	case "classic-subtitle":
		q = new(subtitles.ClassicEvent)
	default:
		return bus.ErrState
	}
	if d.Decode(q) != nil || d.Decode(new(any)) != io.EOF || input.N == 0 {
		return bus.ErrEventWebhook
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	dbPath := (config.Application{Path: path}).UserDatabasePath()
	u := url.URL{Scheme: "file", Path: dbPath, RawQuery: "mode=rw&_pragma=busy_timeout(5000)&_txlock=immediate"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	state, err := q.Deliver(ctx, db, nil)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(state)
}
