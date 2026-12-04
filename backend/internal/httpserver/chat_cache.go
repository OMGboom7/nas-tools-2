package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/rsstaskconfig"
	"github.com/0xforee/nas-tools/backend/internal/sitelogin"
	"github.com/0xforee/nas-tools/backend/internal/sitesignin"
	"github.com/0xforee/nas-tools/backend/internal/transfercache"
)

// The original channel's interactive switch also enables built-in commands
// when no plugin is listening. Retain the cutover time across restarts so old
// deliveries cannot erase entries created after a channel change.
func (api *siteSigninAPI) chatReceiver(ctx context.Context, establish bool) (sitesignin.Control, []siteSigninRemoteSource, error) {
	var none sitesignin.Control
	if api.login == nil || !api.login.pureGo || api.system == nil || api.channels == nil {
		return none, nil, sitesignin.ErrScope
	}
	cfg, err := api.login.config.Snapshot()
	if err != nil {
		return none, nil, err
	}
	sources, channels, err := api.configuredRemoteSources(ctx, cfg, false)
	if err != nil {
		return none, nil, err
	}
	if len(sources) == 0 {
		return none, nil, sitesignin.ErrScope
	}
	security := objectValue(cfg["security"])
	digest := sitelogin.Hash([]any{channels, objectValue(cfg["app"])["domain"], objectValue(cfg["app"])["proxies"], objectValue(cfg["laboratory"])["telegram_domain"], security["api_key"], security["telegram_webhook_allow_ip"], security["synology_webhook_allow_ip"]})
	const key = "GoChatReceiver"
	raw, err := api.system.Get(ctx, key)
	if err != nil {
		return none, nil, err
	}
	var saved struct {
		Digest string
		Since  time.Time
	}
	if raw != "" && json.Unmarshal([]byte(raw), &saved) != nil {
		return none, nil, sitesignin.ErrState
	}
	if saved.Digest != digest || saved.Since.IsZero() {
		if !establish {
			return none, nil, sitesignin.ErrScope
		}
		saved.Digest, saved.Since = digest, time.Now().UTC()
		value, err := json.Marshal(saved)
		if err != nil {
			return none, nil, err
		}
		if err := api.system.UpdateMany(ctx, []string{key}, func(actual map[string]string) (map[string]string, error) {
			if actual[key] != raw {
				return nil, sitesignin.ErrState
			}
			return map[string]string{key: string(value)}, nil
		}); err != nil {
			return none, nil, err
		}
	}
	scope := sitesignin.Scope{ID: sitelogin.Hash(saved), PluginDigest: sitesignin.ChatReceiver, CommandDigest: channels, Created: saved.Since.Format(time.RFC3339Nano), Options: sitesignin.Options{Remote: true}}
	return sitesignin.Control{Enabled: true, Scope: scope}, sources, nil
}

func (api *siteSigninAPI) chatJobAvailable(command string) bool {
	switch command {
	case "/udt":
		return api.maintenance != nil
	case "/ptt", "/rst", "/utf":
		return api.organizer != nil && api.organizer.jobs != nil
	case "/ptr":
		return api.removal != nil
	case "/ssa", "/rss":
		return api.subscriptions != nil && api.subscriptions.planner.search != nil && api.subscriptions.feeds != nil
	}
	return false
}

func (api *siteSigninAPI) systemChatCommand(ctx context.Context, c sitesignin.Control, source siteSigninRemoteSource, id, user, username, command string) error {
	if api.login == nil || !api.login.pureGo || api.system == nil || !validReplyRecipient(source.channel.Type, user) || !source.allowed(user, command) || api.remoteCurrent(ctx, c) != nil {
		return sitesignin.ErrScope
	}
	spec, queued := chatJobs[command]
	if queued && !api.chatJobAvailable(command) {
		return errChatJobUnavailable
	}
	// A provider can redeliver an update after a restart or a credential
	// rotation. A duplicate must not clear newly populated cache rows.
	key := sitelogin.Hash([]any{source.channel.Type, source.channel.ID, id})
	err := api.system.Transaction(ctx, func(tx *sql.Tx) error {
		// Reuse the first built-in commands' ledger across upgrades. A provider
		// update ID identifies the message, even if a replay changes its text.
		if _, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS GO_CHAT_CACHE_COMMANDS(ID TEXT PRIMARY KEY, COMMAND TEXT NOT NULL)"); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "INSERT INTO GO_CHAT_CACHE_COMMANDS VALUES(?,?) ON CONFLICT(ID) DO NOTHING", key, command)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		if err := bus.PublishSignal(ctx, tx, "message.incoming", key, source.digest, remoteMessageData(source.channel.Type, user, username, command)); err != nil {
			return err
		}
		if original, ok := chatSyncConfirmation(command); ok {
			return confirmChatSync(ctx, tx, source, key, user, original)
		}
		if queued {
			return spec.queue(ctx, tx, api, key, source.digest, user, source.channel.ID)
		}
		var reply string
		switch command {
		case "/tbl":
			reply = "transfer_cache_ack"
			err = transfercache.ClearTx(ctx, tx)
		case "/trh":
			reply = "rss_cache_ack"
			err = rsstaskconfig.ClearSubscriptionCacheTx(ctx, tx)
		default:
			return sitesignin.ErrScope
		}
		if err != nil {
			return err
		}
		// This also checks the exact active channel in the write transaction.
		return bus.EmitInteractiveReply(ctx, tx, reply, key, key, source.digest, user, source.channel.ID)
	})
	if errors.Is(err, bus.ErrState) {
		return sitesignin.ErrScope
	}
	if err != nil {
		return errors.Join(errChatCommandCommit, err)
	}
	return nil
}
