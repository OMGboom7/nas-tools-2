package subtitles

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/bus"
)

type ClassicEvent struct {
	ID        string         `json:"id"`
	Settings  map[string]any `json:"settings"`
	MediaType string         `json:"media_type"`
	File      string         `json:"file"`
	Extension string         `json:"extension"`
	Bluray    bool           `json:"bluray"`
}

// Old settings forms can leave one side of a mapping empty. That pair was
// ignored by the listener, including when the empty value was stored as null.
func classicConfig(values map[string]any) (Config, error) {
	settings := map[string]any{"host": values["host"], "api_key": values["api_key"]}
	for _, suffix := range []string{"", "2", "3"} {
		local, remote := "local_path"+suffix, "remote_path"+suffix
		if values[local] != nil && values[local] != "" && values[remote] != nil && values[remote] != "" {
			settings[local], settings[remote] = values[local], values[remote]
		}
	}
	return Parse(settings)
}

func (e ClassicEvent) payload(c Config) (Payload, error) {
	file, err := portablePath(e.File)
	if err != nil || strings.HasSuffix(e.File, "/") || strings.HasSuffix(e.File, `\`) {
		return Payload{}, ErrConfig
	}
	// Classic media reports localized type names. All non-movie entries used
	// the TV flag, including unclassified titles.
	kind := "电视剧"
	if e.MediaType == "电影" {
		kind = e.MediaType
	}
	if e.Bluray {
		// The organizer's file is its planned filename inside the published
		// disc directory; custom file and directory templates can differ.
		directory := strings.TrimSuffix(file, path.Base(file))
		return c.BluRayPayload(directory, kind)
	}
	if e.Extension != "" && (!strings.HasPrefix(e.Extension, ".") || strings.ContainsAny(e.Extension, `/\`)) {
		return Payload{}, ErrConfig
	}
	name := path.Base(file)
	ext := path.Ext(name)
	if strings.TrimLeft(strings.TrimSuffix(name, ext), ".") == "" {
		ext = ""
	}
	if ext != e.Extension {
		file += e.Extension
	}
	return c.Payload(file, kind)
}

func (e ClassicEvent) Deliver(ctx context.Context, db *sql.DB, transport http.RoundTripper) (string, error) {
	if len(e.ID) != 32 || strings.ToLower(e.ID) != e.ID {
		return "", ErrState
	}
	if _, err := hex.DecodeString(e.ID); err != nil {
		return "", ErrState
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	values, installed, err := installedSettings(ctx, tx)
	if err != nil || !installed {
		return "inactive", err
	}
	c, err := classicConfig(values)
	if err != nil {
		return "", err
	}
	expected, err := classicConfig(e.Settings)
	if err != nil || bus.Hash(expected) != bus.Hash(c) {
		return "inactive", nil
	}
	p, err := e.payload(c)
	if err != nil {
		return "", err
	}

	digest := bus.Hash([]any{c, p})
	state, err := claimClassicEvent(ctx, tx, e.ID, digest)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if state != "claimed" {
		return state, nil
	}
	_, err = Submit(ctx, c, p, transport)
	state = "sent"
	if err != nil {
		state = "uncertain"
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	res, err := db.ExecContext(finish, `UPDATE GO_CLASSIC_SUBTITLE_EVENTS SET STATE=? WHERE ID=? AND DIGEST=? AND STATE='intent'`, state, e.ID, digest)
	if err != nil {
		return "", err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return "", errors.Join(ErrState, err)
	}
	return state, nil
}

func claimClassicEvent(ctx context.Context, tx *sql.Tx, id, digest string) (string, error) {
	// Keep a permanent occurrence receipt and a separate 128-entry LRU of
	// service requests. Evicting a file permits a new event, never an old replay.
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS GO_CLASSIC_SUBTITLE_EVENTS(ID TEXT PRIMARY KEY,DIGEST TEXT NOT NULL,STATE TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS GO_CLASSIC_SUBTITLE_RECENT(DIGEST TEXT NOT NULL UNIQUE)`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return "", err
		}
	}
	var previous, state string
	err := tx.QueryRowContext(ctx, `SELECT DIGEST,STATE FROM GO_CLASSIC_SUBTITLE_EVENTS WHERE ID=?`, id).Scan(&previous, &state)
	if err == nil {
		if previous != digest {
			return "", ErrState
		}
		return state, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	seen, err := tx.ExecContext(ctx, `DELETE FROM GO_CLASSIC_SUBTITLE_RECENT WHERE DIGEST=?`, digest)
	if err != nil {
		return "", err
	}
	n, err := seen.RowsAffected()
	if err != nil {
		return "", err
	}
	state = "intent"
	if n != 0 {
		state = "duplicate"
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO GO_CLASSIC_SUBTITLE_RECENT(DIGEST) VALUES(?)`, digest); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM GO_CLASSIC_SUBTITLE_RECENT WHERE rowid IN
		(SELECT rowid FROM GO_CLASSIC_SUBTITLE_RECENT ORDER BY rowid DESC LIMIT -1 OFFSET 128)`); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO GO_CLASSIC_SUBTITLE_EVENTS(ID,DIGEST,STATE) VALUES(?,?,?)`, id, digest, state); err != nil {
		return "", err
	}
	if state == "intent" {
		return "claimed", nil
	}
	return state, nil
}
