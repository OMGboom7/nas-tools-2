package httpserver

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/removalrule"
)

const previewRemoval = "get_remove_torrents"
const executeRemoval = "auto_remove_torrents"

type removalClient struct {
	inventory    func(context.Context) ([]removalrule.Torrent, error)
	stop, remove func(context.Context, string) error
	removeFiles  func(context.Context, []string) error
}

func removalRemote(d downloadService, item downloaderconfig.Downloader) (removalClient, error) {
	switch item.Type {
	case "qbittorrent":
		c, e := d.qbProfileClient(item)
		if e != nil {
			return removalClient{}, e
		}
		return removalClient{c.RemovalInventory, c.StopForOrganization, c.RemoveOrganizationTask, c.RemoveBrushTasks}, nil
	case "transmission":
		c, e := d.profileClient(item)
		if e != nil {
			return removalClient{}, e
		}
		return removalClient{c.RemovalInventory, func(ctx context.Context, id string) error { return c.Control(ctx, id, "stop") }, c.RemoveOrganizationTask, c.RemoveBrushTasks}, nil
	}
	return removalClient{}, errors.New("不支持的自动删种下载器")
}

const removalJournal = `CREATE TABLE IF NOT EXISTS GO_AUTO_REMOVE_INTENT (
 CLIENT_ID INTEGER NOT NULL,HASH TEXT NOT NULL,ADDED INTEGER NOT NULL,CLIENT_DIGEST TEXT NOT NULL,IDENTITY TEXT NOT NULL,
 ACTION INTEGER NOT NULL,STATE TEXT NOT NULL,BATCH TEXT NOT NULL,TASK_ID INTEGER NOT NULL,TASK_NAME TEXT NOT NULL,
 TITLE TEXT NOT NULL,SITE TEXT NOT NULL,SIZE INTEGER NOT NULL,
 PRIMARY KEY(CLIENT_ID,HASH,ADDED));`

type removalRun struct {
	db      *sql.DB
	service downloadService
	task    removalTask
	item    downloaderconfig.Downloader
	rule    removalrule.Rule
	client  removalClient
}

func (t *removalRun) snapshot(ctx context.Context, db subscriptionRowReader) error {
	tasks, e := removalTasks(ctx, db, t.task.ID)
	if e != nil {
		return e
	}
	if len(tasks) != 1 || bus.Hash(tasks[0]) != bus.Hash(t.task) {
		return errors.New("自动删种任务已变更")
	}
	item, e := downloaderconfig.GetIn(ctx, db, t.item.ID)
	if e != nil {
		return e
	}
	if bus.Hash(item) != bus.Hash(t.item) {
		return errors.New("下载器配置已变更")
	}
	return nil
}
func (t *removalRun) candidates(ctx context.Context) ([]removalrule.Torrent, []removalrule.Torrent, error) {
	all, e := t.client.inventory(ctx)
	if e != nil {
		return nil, nil, e
	}
	selected, e := t.rule.Select(all, t.item.Type, t.task.OnlyNastool == 1, t.task.SameData == 1, time.Now())
	if e == nil {
		e = t.snapshot(ctx, t.db)
	}
	return selected, all, e
}
func stoppedRemoval(s string) bool {
	return s == "stopped" || s == "pausedUP" || s == "pausedDL" || s == "stoppedDL" || s == "stoppedUP"
}
func removalIdentity(v removalrule.Torrent) string {
	return bus.Hash([]any{v.ID, v.Added, v.Name, v.Size, v.Directory})
}

func (t *removalRun) recover(ctx context.Context, all []removalrule.Torrent) error {
	current := map[string]removalrule.Torrent{}
	for _, v := range all {
		current[v.ID] = v
	}
	tx, e := t.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	rows, e := tx.QueryContext(ctx, "SELECT HASH,ADDED,IDENTITY,ACTION FROM GO_AUTO_REMOVE_INTENT WHERE CLIENT_ID=? AND CLIENT_DIGEST=? AND STATE='issued'", t.item.ID, bus.Hash(t.item))
	if e != nil {
		return e
	}
	type key struct {
		id    string
		added int64
	}
	var confirmed []key
	for rows.Next() {
		var k key
		var identity string
		var action int
		if e = rows.Scan(&k.id, &k.added, &identity, &action); e != nil {
			rows.Close()
			return e
		}
		v, exists := current[k.id]
		if action != 1 && !exists || action == 1 && exists && identity == removalIdentity(v) && stoppedRemoval(v.State) {
			confirmed = append(confirmed, k)
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for _, k := range confirmed {
		if _, e = tx.ExecContext(ctx, "UPDATE GO_AUTO_REMOVE_INTENT SET STATE='confirmed' WHERE CLIENT_ID=? AND HASH=? AND ADDED=?", t.item.ID, k.id, k.added); e != nil {
			return e
		}
	}
	return tx.Commit()
}
func flushRemovalNotices(ctx context.Context, db *sql.DB, path string) error {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	rows, e := tx.QueryContext(ctx, "SELECT BATCH,TASK_NAME,ACTION,TITLE,SITE,SIZE,HASH FROM GO_AUTO_REMOVE_INTENT WHERE STATE='confirmed' ORDER BY BATCH,TITLE,HASH")
	if e != nil {
		return e
	}
	type group struct {
		task          string
		action        int
		items, hashes []string
	}
	groups := map[string]*group{}
	for rows.Next() {
		var batch, task, name, site, hash string
		var size int64
		var action int
		if e = rows.Scan(&batch, &task, &action, &name, &site, &size, &hash); e != nil {
			rows.Close()
			return e
		}
		g := groups[batch]
		if g == nil {
			g = &group{task: task, action: action}
			groups[batch] = g
		}
		g.items = append(g.items, fmt.Sprintf("%s 来自站点：%s 大小：%.3f GB", name, site, float64(size)/(1<<30)))
		g.hashes = append(g.hashes, hash)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for batch, g := range groups {
		verb := map[int]string{1: "已暂停", 2: "已移除（保留数据）", 3: "已移除（请求删除数据）"}[g.action]
		key := bus.Hash([]any{batch, g.hashes})
		body := fmt.Sprintf("%s %d 个种子\n%s", verb, len(g.items), strings.Join(g.items, "\n"))
		if e = emitBrushMessage(ctx, tx, "auto_remove_torrents", key, "auto-remove:"+batch, "自动删种任务："+g.task, body, classicPageLink(path, "torrent_remove")); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, "UPDATE GO_AUTO_REMOVE_INTENT SET STATE='notified' WHERE BATCH=? AND STATE='confirmed'", batch); e != nil {
			return e
		}
	}
	return tx.Commit()
}
func (t *removalRun) issue(ctx context.Context, v removalrule.Torrent, batch string) (bool, error) {
	tx, e := t.db.BeginTx(ctx, nil)
	if e != nil {
		return false, e
	}
	defer tx.Rollback()
	if e = t.snapshot(ctx, tx); e != nil {
		return false, e
	}
	result, e := tx.ExecContext(ctx, `INSERT INTO GO_AUTO_REMOVE_INTENT VALUES(?,?,?,?,?,?,'issued',?,?,?,?,?,?) ON CONFLICT(CLIENT_ID,HASH,ADDED) DO UPDATE SET ACTION=excluded.ACTION,STATE='issued',BATCH=excluded.BATCH,TASK_ID=excluded.TASK_ID,TASK_NAME=excluded.TASK_NAME,TITLE=excluded.TITLE,SITE=excluded.SITE,SIZE=excluded.SIZE WHERE STATE='notified' AND GO_AUTO_REMOVE_INTENT.ACTION=1 AND IDENTITY=excluded.IDENTITY AND CLIENT_DIGEST=excluded.CLIENT_DIGEST`, t.item.ID, v.ID, v.Added, bus.Hash(t.item), removalIdentity(v), t.task.Action, batch, t.task.ID, t.task.Name, v.Name, v.Site, v.Size)
	if e != nil {
		return false, e
	}
	n, e := result.RowsAffected()
	if e != nil {
		return false, e
	}
	return n == 1, tx.Commit()
}
func (t *removalRun) apply(ctx context.Context, original removalrule.Torrent, batch string) error {
	ctx, release, e := t.service.seedingGuard(ctx, t.item.ID, original.ID)
	if e != nil {
		return e
	}
	defer release()
	key := qbProfileGuard(t.item.ID, original.ID)
	if t.item.Type == "transmission" {
		key = profileGuard(t.item.ID, original.ID)
	}
	guard, e := (*t.service.manualGuards).AcquireJob(ctx, key)
	if e != nil {
		return e
	}
	defer guard.Close()
	if t.item.Type == "qbittorrent" {
		e = t.service.checkQbProfileReady(ctx, t.item, original.ID)
	} else {
		e = t.service.checkTransmissionProfileReady(ctx, t.item, original.ID)
	}
	if e != nil {
		return e
	}
	kind := "remove"
	if t.task.Action == 1 {
		kind = "stop"
	}
	if e = t.service.checkSeedingAction(ctx, t.item, original.ID, kind); e != nil {
		return e
	}
	selected, all, e := t.candidates(ctx)
	if e != nil {
		return e
	}
	for _, v := range selected {
		if removalIdentity(v) != removalIdentity(original) {
			continue
		}
		if t.task.Action == 1 && stoppedRemoval(v.State) {
			return nil
		}
		if t.task.Action == 3 {
			// Removing shared payload can interrupt another local seed. Apply its PT
			// constraints as well, even when it was outside the selection filters.
			for _, peer := range all {
				if peer.ID != v.ID && peer.Name == v.Name && peer.Directory == v.Directory {
					peerCtx, releasePeer, err := t.service.seedingGuard(ctx, t.item.ID, peer.ID)
					if err != nil {
						return err
					}
					defer releasePeer()
					if e = t.service.checkSeedingAction(peerCtx, t.item, peer.ID, "remove"); e != nil {
						return e
					}
				}
			}
		}
		issued, e := t.issue(ctx, v, batch)
		if e != nil {
			return e
		}
		if !issued {
			return errors.New("原操作待核实")
		}
		switch t.task.Action {
		case 1:
			return t.client.stop(ctx, v.ID)
		case 2:
			return t.client.remove(ctx, v.ID)
		case 3:
			return t.client.removeFiles(ctx, []string{v.ID})
		}
	}
	return nil
}

func removalReview(task removalTask, item downloaderconfig.Downloader, selected []removalrule.Torrent) string {
	ids := make([]string, 0, len(selected))
	for _, v := range selected {
		ids = append(ids, removalIdentity(v))
	}
	sort.Strings(ids)
	return bus.Hash([]any{task, item, ids})
}

func removalTaskClient(ctx context.Context, db subscriptionRowReader, t removalTask) (downloaderconfig.Downloader, error) {
	id, err := strconv.ParseInt(t.Downloader, 10, 64)
	if err != nil {
		return downloaderconfig.Downloader{}, downloaderconfig.ErrNotFound
	}
	return downloaderconfig.GetIn(ctx, db, id)
}

func runRemovalTask(ctx context.Context, path string, db *sql.DB, d downloadService, t removalTask, item downloaderconfig.Downloader, execute bool, review *string) ([]removalrule.Torrent, error) {
	if item.Enabled == 0 {
		return nil, errors.New("下载器未启用")
	}
	rule, e := removalrule.Compile(t.Config)
	if e != nil {
		return nil, e
	}
	client, e := removalRemote(d, item)
	if e != nil {
		return nil, e
	}
	r := removalRun{db: db, service: d, task: t, item: item, rule: rule, client: client}
	if !execute {
		selected, _, e := r.candidates(ctx)
		if e == nil && review != nil {
			*review = removalReview(t, item, selected)
		}
		return selected, e
	}
	if t.Action < 1 || t.Action > 3 || t.OnlyNastool < 0 || t.OnlyNastool > 1 || t.SameData < 0 || t.SameData > 1 {
		return nil, errors.New("自动删种动作无效")
	}
	guard, e := (*d.manualGuards).AcquireJob(ctx, "classic-auto-remove")
	if e != nil {
		return nil, e
	}
	defer guard.Close()
	if _, e = db.ExecContext(ctx, removalJournal); e != nil {
		return nil, e
	}
	selected, all, e := r.candidates(ctx)
	if e != nil {
		return nil, e
	}
	if review != nil && *review != removalReview(t, item, selected) {
		return nil, errors.New("候选种子已变更")
	}
	if e = r.recover(ctx, all); e != nil {
		return nil, e
	}
	if e = flushRemovalNotices(ctx, db, path); e != nil {
		return nil, e
	}
	var failed error
	batch := rand.Text()
	// Process auxiliary matches while the primary still satisfies the rule.
	slices.SortStableFunc(selected, func(a, b removalrule.Torrent) int {
		if a.Auxiliary == b.Auxiliary {
			return 0
		}
		if a.Auxiliary {
			return -1
		}
		return 1
	})
	for _, v := range selected {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err := r.apply(ctx, v, batch); err != nil {
			failed = err
		}
	}
	if len(selected) > 0 {
		all, e = client.inventory(ctx)
		if e != nil {
			return nil, e
		}
		if e = r.snapshot(ctx, db); e != nil {
			return nil, e
		}
		if e = r.recover(ctx, all); e != nil {
			return nil, e
		}
		if e = flushRemovalNotices(ctx, db, path); e != nil {
			return nil, e
		}
	}
	var pending bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM GO_AUTO_REMOVE_INTENT WHERE BATCH=? AND STATE='issued')", batch).Scan(&pending); err != nil {
		return nil, err
	}
	if pending {
		return selected, errors.New("下载器结果待核对")
	}
	return selected, failed
}

func removalRuntime(ctx context.Context, path, cmd string, in map[string]any, transport http.RoundTripper) (map[string]any, error) {
	dbPath := (config.Application{Path: path}).UserDatabasePath()
	db, e := (subscriptionService{databasePath: dbPath}).openNativeSubscriptionWriteDatabase()
	if e != nil {
		return nil, e
	}
	defer db.Close()
	ids := []int64{}
	raw := in["tid"]
	if list, ok := raw.([]any); ok {
		for _, v := range list {
			id, e := removalNumber(text(v))
			if e != nil || id == 0 {
				return nil, errors.New("任务编号无效")
			}
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	} else if s := text(raw); s != "" {
		id, e := removalNumber(s)
		if e != nil || id == 0 {
			return nil, errors.New("任务编号无效")
		}
		ids = append(ids, id)
	}
	if (cmd == previewRemoval || in["review"] != nil) && len(ids) != 1 {
		return map[string]any{"code": 1, "msg": "未获取到符合处理条件种子"}, nil
	}
	var lookup int64
	if len(ids) == 1 {
		lookup = ids[0]
	}
	tasks, e := removalTasks(ctx, db, lookup)
	if e != nil {
		return nil, e
	}
	if in["review"] != nil && len(tasks) != 1 {
		return map[string]any{"code": 1, "msg": "任务已变更或删除"}, nil
	}
	clients, e := downloaderconfig.Open(dbPath)
	if e != nil {
		return nil, e
	}
	defer clients.Close()
	var jobs *organization.Store
	if cmd == executeRemoval {
		jobs, e = organization.OpenStore(dbPath)
		if e != nil {
			return nil, e
		}
		defer jobs.Close()
	}
	service := downloadService{client: &http.Client{Transport: transport}, downloaders: clients, manualGuards: &jobs}
	var failed error
	for _, t := range tasks {
		if len(ids) == 0 && !t.active() || len(ids) > 0 && !slices.Contains(ids, t.ID) {
			continue
		}
		if expected := text(in["scheduled"]); expected != "" && (expected != bus.Hash(t) || t.Enabled != 1) {
			continue
		}
		var review *string
		if v, ok := in["review"].(string); ok {
			review = &v
		}
		item, e := removalTaskClient(ctx, db, t)
		if e != nil {
			failed = e
			continue
		}
		selected, e := runRemovalTask(ctx, path, db, service, t, item, cmd == executeRemoval, review)
		if e != nil {
			failed = e
			continue
		}
		if cmd == previewRemoval && review != nil {
			return map[string]any{"code": 0, "data": selected, "review": *review, "rule": t}, nil
		}
		if cmd == previewRemoval && len(selected) > 0 {
			return map[string]any{"code": 0, "data": selected}, nil
		}
	}
	if failed != nil {
		return map[string]any{"code": 1, "msg": "自动删种任务未全部完成，请核对下载器状态和任务条件"}, failed
	}
	if cmd == previewRemoval {
		return map[string]any{"code": 1, "msg": "未获取到符合处理条件种子"}, nil
	}
	return map[string]any{"code": 0}, nil
}

// Read back outstanding commands even after the originating rule was disabled
// or deleted. This path never sends a second stop or removal request.
func recoverRemovalIntents(ctx context.Context, db *sql.DB, path string, transport http.RoundTripper) error {
	var exists bool
	if e := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='GO_AUTO_REMOVE_INTENT')").Scan(&exists); e != nil || !exists {
		return e
	}
	dbPath := (config.Application{Path: path}).UserDatabasePath()
	locks, e := organization.OpenJobLocks(dbPath)
	if e != nil {
		return e
	}
	guard, e := locks.AcquireJob(ctx, "classic-auto-remove")
	if errors.Is(e, organization.ErrBusy) {
		return nil
	}
	if e != nil {
		return e
	}
	defer guard.Close()
	rows, e := db.QueryContext(ctx, "SELECT DISTINCT CLIENT_ID,CLIENT_DIGEST FROM GO_AUTO_REMOVE_INTENT WHERE STATE='issued'")
	if e != nil {
		return e
	}
	type scope struct {
		id     int64
		digest string
	}
	var pending []scope
	for rows.Next() {
		var s scope
		if e = rows.Scan(&s.id, &s.digest); e != nil {
			rows.Close()
			return e
		}
		pending = append(pending, s)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	var failed error
	for _, s := range pending {
		item, e := downloaderconfig.GetIn(ctx, db, s.id)
		if e != nil || item.Enabled == 0 || bus.Hash(item) != s.digest {
			continue
		}
		c, e := removalRemote(downloadService{client: &http.Client{Transport: transport}}, item)
		if e != nil {
			failed = e
			continue
		}
		all, e := c.inventory(ctx)
		if e != nil {
			failed = e
			continue
		}
		r := removalRun{db: db, item: item}
		if e = r.recover(ctx, all); e != nil {
			failed = e
		}
	}
	if e = flushRemovalNotices(ctx, db, path); e != nil {
		return e
	}
	return failed
}
