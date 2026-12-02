package httpserver

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/mediaserver"
)

type classicRefreshEvent struct {
	ID       string                   `json:"id"`
	Type     string                   `json:"type"`
	Settings map[string]any           `json:"settings"`
	Item     *mediaserver.RefreshItem `json:"item"`
}
type classicRefreshWorker struct {
	db    *sql.DB
	api   *mediaRefreshAPI
	owner string
}

func (w *classicRefreshWorker) scope(ctx context.Context) (mediaRefreshConnection, map[string]any, string, error) {
	values, plugin, err := mediaserver.ClassicRefreshSettings(ctx, w.db)
	if err != nil || !truthy(values["enable"]) {
		return mediaRefreshConnection{}, nil, "", err
	}
	spec, err := w.api.spec()
	return spec, values, mediaserver.RefreshDigest([]string{plugin, spec.digest}), err
}

func (w *classicRefreshWorker) enqueue(ctx context.Context, e classicRefreshEvent) (string, error) {
	if !refreshID(e.ID, 32) || e.Type != "transfer.finished" && e.Type != "refresh.mediaserver" {
		return "", mediaserver.ErrRefreshState
	}
	digest := mediaserver.RefreshDigest(e)
	if e.Item != nil {
		item := *e.Item
		item.Directory = false
		item.Type = map[string]string{"电影": "MOV", "电视剧": "TV", "动漫": "ANIME"}[item.Type]
		// The classic event reports the published path for both files and discs.
		if info, err := os.Stat(item.TargetPath); err == nil {
			item.Directory = info.IsDir()
		}
		if !mediaserver.ValidRefreshItems([]mediaserver.RefreshItem{item}) {
			return "", mediaserver.ErrRefreshState
		}
		e.Item = &item
	} else if e.Type == "transfer.finished" {
		return "", mediaserver.ErrRefreshState
	}
	_, settings, scope, err := w.scope(ctx)
	if err != nil {
		return "", err
	}
	if settings == nil || mediaserver.RefreshDigest(settings) != mediaserver.RefreshDigest(e.Settings) {
		return "inactive", nil
	}
	delay, err := refreshDelay(settings["delay"])
	if err != nil {
		return "", err
	}
	item, err := json.Marshal(e.Item)
	if err != nil {
		return "", err
	}
	binding := mediaserver.RefreshDigest([]string{e.ID, scope, string(item)})
	res, err := w.db.ExecContext(ctx, `INSERT INTO GO_CLASSIC_REFRESH_EVENTS(ID,DIGEST,OWNER,SCOPE,ITEM,BINDING,DUE,STATE) VALUES(?,?,?,?,?,?,?,'queued') ON CONFLICT(ID) DO NOTHING`, e.ID, digest, w.owner, scope, string(item), binding, time.Now().Add(time.Duration(delay)*time.Second).UnixMilli())
	if err != nil {
		return "", err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return "", err
	}
	if n == 0 {
		var saved, state, owner string
		if err := w.db.QueryRowContext(ctx, "SELECT DIGEST,STATE,OWNER FROM GO_CLASSIC_REFRESH_EVENTS WHERE ID=?", e.ID).Scan(&saved, &state, &owner); err != nil {
			return "", err
		}
		if saved != digest || state == "queued" && owner != w.owner {
			return "", mediaserver.ErrRefreshState
		}
		return state, nil
	}
	if delay > 0 {
		return "queued", nil
	}
	return w.dispatch(ctx, e.ID)
}

func (w *classicRefreshWorker) dispatch(ctx context.Context, id string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var scope, raw, binding string
	err := w.db.QueryRowContext(ctx, `UPDATE GO_CLASSIC_REFRESH_EVENTS SET STATE='intent' WHERE ID=? AND OWNER=? AND STATE='queued' AND DUE<=? RETURNING SCOPE,ITEM,BINDING`, id, w.owner, time.Now().UnixMilli()).Scan(&scope, &raw, &binding)
	if err != nil {
		return "", err
	}
	state := "blocked"
	if mediaserver.RefreshDigest([]string{id, scope, raw}) == binding {
		state = w.scan(ctx, scope, raw, id)
	}
	save, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	res, err := w.db.ExecContext(save, `UPDATE GO_CLASSIC_REFRESH_EVENTS SET STATE=?,ITEM='' WHERE ID=? AND OWNER=? AND STATE='intent'`, state, id, w.owner)
	if err != nil {
		return "", err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return "", mediaserver.ErrRefreshState
	}
	return state, nil
}

func (w *classicRefreshWorker) scan(ctx context.Context, scope, raw, id string) string {
	var item *mediaserver.RefreshItem
	if json.Unmarshal([]byte(raw), &item) != nil {
		return "blocked"
	}
	var items []mediaserver.RefreshItem
	if item != nil {
		items = []mediaserver.RefreshItem{*item}
	}
	spec, _, current, err := w.scope(ctx)
	if err != nil || current != scope {
		return "blocked"
	}
	client, err := w.api.resolve(ctx, spec, mediaserver.RefreshControl{Epoch: w.owner, PlexAccount: spec.cloud})
	if err != nil {
		return "blocked"
	}
	plan, err := client.PlanRefresh(ctx, items, item == nil)
	if err != nil {
		return "blocked"
	}
	if len(plan.Targets) == 0 {
		return "unchanged"
	}
	for i, target := range plan.Targets {
		_, _, current, err = w.scope(ctx)
		if err != nil || current != scope {
			return "blocked"
		}
		server, err := client.RefreshIdentity(ctx)
		if err != nil || server != plan.ServerID {
			return "blocked"
		}
		_, _, current, err = w.scope(ctx)
		if err != nil || current != scope {
			return "blocked"
		}
		if _, err = w.db.ExecContext(ctx, `INSERT INTO GO_CLASSIC_REFRESH_TARGETS(EVENT,ORDINAL,DIGEST,STATE) VALUES(?,?,?,'intent')`, id, i, mediaserver.RefreshDigest([]any{server, target})); err != nil {
			return "uncertain"
		}
		state := "accepted"
		if client.SendRefresh(ctx, target) != nil {
			state = "uncertain"
		}
		result, err := w.db.ExecContext(ctx, `UPDATE GO_CLASSIC_REFRESH_TARGETS SET STATE=? WHERE EVENT=? AND ORDINAL=? AND STATE='intent'`, state, id, i)
		if err != nil {
			return "uncertain"
		}
		if n, e := result.RowsAffected(); e != nil || n != 1 || state != "accepted" {
			return "uncertain"
		}
	}
	return "accepted"
}

func ClassicMediaRefreshCommand(ctx context.Context, path, owner string, in io.Reader, out io.Writer) error {
	if flag := os.Getenv("NASTOOL_DISABLE_LEGACY"); flag != "" && flag != "false" {
		return mediaserver.ErrRefreshState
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
	if !refreshID(owner, 32) {
		return mediaserver.ErrRefreshState
	}
	worker := classicRefreshWorker{db: db, owner: owner, api: &mediaRefreshAPI{organizer: &organizationAPI{service: subscriptionService{configStore: config.NewStore(path)}}, connection: mediaSyncAPI{transport: http.DefaultTransport}}}
	return worker.serve(ctx, in, out)
}

func (w *classicRefreshWorker) serve(ctx context.Context, in io.Reader, out io.Writer) error {
	_, err := w.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS GO_CLASSIC_REFRESH_EVENTS(ID TEXT PRIMARY KEY,DIGEST TEXT NOT NULL,OWNER TEXT NOT NULL,SCOPE TEXT NOT NULL,ITEM TEXT NOT NULL,BINDING TEXT NOT NULL,DUE INTEGER NOT NULL,STATE TEXT NOT NULL);
	CREATE INDEX IF NOT EXISTS GO_CLASSIC_REFRESH_DUE ON GO_CLASSIC_REFRESH_EVENTS(OWNER,STATE,DUE);
	CREATE TABLE IF NOT EXISTS GO_CLASSIC_REFRESH_TARGETS(EVENT TEXT NOT NULL,ORDINAL INTEGER NOT NULL,DIGEST TEXT NOT NULL,STATE TEXT NOT NULL,PRIMARY KEY(EVENT,ORDINAL));`)
	if err != nil {
		return err
	}
	defer func() {
		save, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_, err := w.db.ExecContext(save, "UPDATE GO_CLASSIC_REFRESH_EVENTS SET STATE='canceled',ITEM='' WHERE OWNER=? AND STATE='queued'", w.owner)
		if err != nil {
			slog.Error("classic media refresh shutdown unavailable")
		}
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	input := make(chan []byte)
	go func() {
		defer cancel()
		scanner := bufio.NewScanner(in)
		scanner.Buffer(make([]byte, 4096), 256<<10)
		for scanner.Scan() {
			line := bytes.Clone(scanner.Bytes())
			select {
			case input <- line:
			case <-ctx.Done():
				return
			}
		}
	}()
	encoder := json.NewEncoder(out)
	for ctx.Err() == nil {
		var id string
		var due int64
		err := w.db.QueryRowContext(ctx, "SELECT ID,DUE FROM GO_CLASSIC_REFRESH_EVENTS WHERE OWNER=? AND STATE='queued' ORDER BY DUE, rowid LIMIT 1", w.owner).Scan(&id, &due)
		var alarm <-chan time.Time
		if err == nil {
			alarm = time.After(time.Until(time.UnixMilli(due)))
		} else if !errors.Is(err, sql.ErrNoRows) {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-alarm:
			state, err := w.dispatch(ctx, id)
			if err != nil || state != "accepted" && state != "unchanged" {
				slog.Warn("delayed classic media refresh not confirmed", "event", id)
			}
		case line := <-input:
			var event classicRefreshEvent
			state := "invalid"
			d := json.NewDecoder(bytes.NewReader(line))
			d.DisallowUnknownFields()
			if d.Decode(&event) == nil && d.Decode(new(any)) == io.EOF {
				state, err = w.enqueue(ctx, event)
				if err != nil {
					state = "unconfirmed"
				}
			}
			if err := encoder.Encode(state); err != nil {
				return err
			}
		}
	}
	return nil
}
