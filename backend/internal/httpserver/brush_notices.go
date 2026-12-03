package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/config"
)

func brushPageLink(path string) string { return classicPageLink(path, "brushtask") }

func classicPageLink(path, page string) string {
	cfg, err := config.NewStore(path).Snapshot()
	if err != nil {
		return ""
	}
	return classicPageURL(text(objectValue(cfg["app"])["domain"]), page)
}

func classicPageURL(domain, page string) string {
	domain = strings.TrimRight(domain, "/")
	if domain == "" {
		return ""
	}
	if !strings.Contains(domain, "://") {
		domain = "http://" + domain
	}
	u, err := url.Parse(domain)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	q := u.Query()
	q.Set("next", page)
	u.RawQuery = q.Encode()
	return u.String()
}

type brushMessage struct {
	TaskName, Link string
	Notice         brushNotice
}

func saveBrushNotice(ctx context.Context, tx *sql.Tx, q brushAccountingRequest, row brushAccountRow, client string, n brushNotice) error {
	if n.ID != row.Hash || n.Action != "remove" && n.Action != "throttle" {
		return errBrushDetail
	}
	var m brushMessage
	var enabled bool
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(NAME,''),COALESCE(SENDMESSAGE,'')='Y' FROM SITE_BRUSH_TASK WHERE ID=?", q.TaskID).Scan(&m.TaskName, &enabled); err != nil {
		return err
	}
	if !enabled {
		_, err := tx.ExecContext(ctx, "DELETE FROM GO_BRUSH_NOTICE_INTENT WHERE row_id=? AND action=?", row.ID, n.Action)
		return err
	}
	m.Notice = n
	m.Link = q.link
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO GO_BRUSH_NOTICE_INTENT VALUES(?,?,?,?,?,?,?)
	ON CONFLICT(row_id,action) DO UPDATE SET identity=excluded.identity,client=excluded.client,deadline=excluded.deadline,event_key=excluded.event_key,payload=excluded.payload
	WHERE identity!=excluded.identity OR client!=excluded.client OR deadline!=excluded.deadline`, row.ID, n.Action, row.Identity, client, n.Deadline, bus.Hash([]string{q.Token, n.ID, n.Action}), string(raw))
	return err
}

func confirmBrushNotice(ctx context.Context, tx *sql.Tx, q brushAccountingRequest, row brushAccountRow, client, action, deadline string) error {
	var raw, key string
	err := tx.QueryRowContext(ctx, `SELECT payload,event_key FROM GO_BRUSH_NOTICE_INTENT WHERE row_id=? AND identity=? AND client=? AND action=? AND (action='remove' OR deadline=?)`, row.ID, row.Identity, client, action, deadline).Scan(&raw, &key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var m brushMessage
	if json.Unmarshal([]byte(raw), &m) != nil {
		return errBrushDetail
	}
	n := m.Notice
	title := "【刷流任务 " + m.TaskName + " 限免结束】"
	body := "开启下载限速，限免截止时间：" + n.Deadline + "，种子名称：" + n.Name
	if action == "remove" {
		title = "【刷流任务 " + m.TaskName + " 删除做种】"
		body = fmt.Sprintf("下载器名：%s\n种子名称：%s\n种子大小：%s\n已下载量：%s\n已上传量：%s\n分享比率：%s\n添加时间：%s\n删除时间：%s\n删除规则：%s", n.Client, n.Name, legacyPathFileSize(n.Size), legacyPathFileSize(n.Downloaded), legacyPathFileSize(n.Uploaded), strconv.FormatFloat(n.Ratio, 'f', 2, 64), time.Unix(n.Added, 0).Format(time.DateTime), time.Now().Format(time.DateTime), n.Reason)
	}
	ref := fmt.Sprintf("brush:%d:%d", q.TaskID, row.ID)
	var enabled bool
	if err = tx.QueryRowContext(ctx, "SELECT COALESCE(SENDMESSAGE,'')='Y' FROM SITE_BRUSH_TASK WHERE ID=?", q.TaskID).Scan(&enabled); err != nil {
		return err
	}
	if enabled {
		if err = emitBrushMessage(ctx, tx, "brushtask_remove", key, ref, title, body, m.Link); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM GO_BRUSH_NOTICE_INTENT WHERE row_id=? AND action=?", row.ID, action)
	return err
}

// Use the size from the final receipt. For partial downloads it becomes
// known only after the selected files and remote start have been confirmed.
func emitBrushAdded(ctx context.Context, tx *sql.Tx, token string, rowID int64, q brushDownloadRequest, at string) error {
	var task, client, link string
	err := tx.QueryRowContext(ctx, `SELECT n.task_name,n.client_name,n.link FROM GO_BRUSH_ADD_NOTICE n
	JOIN SITE_BRUSH_TASK t ON t.ID=? WHERE n.token=? AND t.SENDMESSAGE='Y'`, q.TaskID, token).Scan(&task, &client, &link)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	title := "【刷流任务 " + task + " 新增下载】"
	body := fmt.Sprintf("下载器名：%s\n种子名称：%s\n种子大小：%s\n添加时间：%s", client, q.Title, legacyPathFileSize(q.Size), at)
	return emitBrushMessage(ctx, tx, "brushtask_added", token, fmt.Sprintf("brush:%d:%d", q.TaskID, rowID), title, body, link)
}

func emitBrushMessage(ctx context.Context, tx *sql.Tx, kind, key, ref, title, body, link string) error {
	return bus.EmitData(ctx, tx, kind, key, ref, title, body, map[string]any{"classic_notice": map[string]string{"link": link}})
}
