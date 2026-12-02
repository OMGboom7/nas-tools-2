package bus

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// The classic plugin supplies the settings loaded by its own listener. Only
// the matching installed configuration in user.db can select a destination.
type ClassicWebhook struct {
	ID string `json:"id"`
	EventWebhookEnvelope
	URL    string `json:"webhook_url"`
	Method string `json:"method"`
}

func (q ClassicWebhook) claim(ctx context.Context, db *sql.DB) (EventWebhookSpec, string, error) {
	var spec EventWebhookSpec
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return spec, "", err
	}
	defer tx.Rollback()
	installed, err := eventWebhookInstalled(ctx, tx)
	if err != nil || !installed {
		return spec, "inactive", err
	}
	raw, err := eventHookSetting(ctx, tx, EventWebhookKey)
	if err != nil {
		return spec, "", err
	}
	// The classic GET sends only data keys. The Go worker's get_encoding
	// option belongs to its own authorization and never changes this wire form.
	var saved struct {
		URL    string `json:"webhook_url"`
		Method string `json:"method"`
	}
	if raw == "" {
		return spec, "inactive", nil
	}
	if json.Unmarshal([]byte(raw), &saved) != nil {
		return spec, "", ErrEventWebhook
	}
	if saved.URL == "" || saved.URL != q.URL || saved.Method != q.Method {
		return spec, "inactive", nil
	}
	method := "get"
	if saved.Method == "post" {
		method = "post"
	}
	spec = EventWebhookSpec{URL: saved.URL, Method: method, GetEncoding: "legacy"}
	if err := validateEventWebhookURL(spec.URL); err != nil {
		return spec, "", err
	}
	if _, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS GO_CLASSIC_WEBHOOK_RECEIPTS(
		ID TEXT PRIMARY KEY, DIGEST TEXT NOT NULL, STATE TEXT NOT NULL, STATUS INTEGER NOT NULL)`); err != nil {
		return spec, "", err
	}
	digest := Hash(q)
	result, err := tx.ExecContext(ctx, `INSERT INTO GO_CLASSIC_WEBHOOK_RECEIPTS(ID,DIGEST,STATE,STATUS)
		VALUES(?,?,'intent',0) ON CONFLICT(ID) DO NOTHING`, q.ID, digest)
	if err != nil {
		return spec, "", err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return spec, "", err
	}
	if n == 0 {
		var previous, state string
		if err := tx.QueryRowContext(ctx, `SELECT DIGEST,STATE FROM GO_CLASSIC_WEBHOOK_RECEIPTS WHERE ID=?`, q.ID).Scan(&previous, &state); err != nil {
			return spec, "", err
		}
		if previous != digest {
			return spec, "", ErrEventWebhook
		}
		return spec, state, nil
	}
	return spec, "claimed", tx.Commit()
}

func (q ClassicWebhook) Deliver(ctx context.Context, db *sql.DB, transport http.RoundTripper) (string, error) {
	if !eventHookHex(q.ID, 32) || !ValidSignalType(q.Type) {
		return "", ErrEventWebhook
	}
	if _, err := canonicalSignalData(q.Data); err != nil {
		return "", err
	}
	// Python requests iterated dict keys in insertion order for GET. Decode
	// keys directly from the incoming object, before any map normalization.
	var keys []string
	if q.Method != "post" {
		keys = make([]string, 0)
		d := json.NewDecoder(bytes.NewReader(q.Data))
		if _, err := d.Token(); err != nil {
			return "", err
		}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return "", err
			}
			name, ok := key.(string)
			if !ok {
				return "", ErrEventWebhook
			}
			keys = append(keys, name)
			var value json.RawMessage
			if err := d.Decode(&value); err != nil {
				return "", err
			}
		}
	}
	spec, state, err := q.claim(ctx, db)
	if err != nil || state != "claimed" {
		return state, err
	}
	status, ok := sendWebhookEnvelope(ctx, transport, spec, q.EventWebhookEnvelope, q.ID, keys)
	state = "uncertain"
	if ok {
		state = "sent"
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	result, err := db.ExecContext(finish, `UPDATE GO_CLASSIC_WEBHOOK_RECEIPTS SET STATE=?,STATUS=? WHERE ID=? AND STATE='intent' AND DIGEST=?`, state, status, q.ID, Hash(q))
	if err != nil {
		return "", err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return "", errors.Join(ErrEventWebhook, err)
	}
	return state, nil
}
