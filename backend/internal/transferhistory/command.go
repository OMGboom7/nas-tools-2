package transferhistory

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/url"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	_ "modernc.org/sqlite"
)

func Command(ctx context.Context, configPath, op string, in io.Reader, out io.Writer) error {
	input := &io.LimitedReader{R: in, N: 8 << 20}
	d := json.NewDecoder(input)
	d.DisallowUnknownFields()
	var q request
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || input.N == 0 {
		return errInput
	}

	release, err := backuprestore.HoldStartup(configPath)
	if err != nil {
		return err
	}
	defer release()
	values := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)"}}
	switch op {
	case "record", "record-unknown", "resolve", "delete-history", "delete-unknown", "clear-pending":
		values.Set("mode", "rw")
		values.Set("_txlock", "immediate")
	}
	u := url.URL{Scheme: "file", Path: (config.Application{Path: configPath}).UserDatabasePath(), RawQuery: values.Encode()}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := apply(ctx, tx, op, q)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
