package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/removalrule"
)

const (
	readRemovalTasks  = "get_torrent_remove_task"
	saveRemovalTask   = "update_torrent_remove_task"
	deleteRemovalTask = "delete_torrent_remove_task"
)

type removalTask struct {
	ID          int64          `json:"id"`
	Name        string         `json:"name"`
	Action      int            `json:"action"`
	Interval    int64          `json:"interval"`
	Enabled     int            `json:"enabled"`
	SameData    int            `json:"samedata"`
	OnlyNastool int            `json:"onlynastool"`
	Downloader  string         `json:"downloader"`
	ClientName  string         `json:"downloader_name"`
	ClientType  string         `json:"downloader_type"`
	Config      map[string]any `json:"config"`
}

func (t removalTask) active() bool {
	return t.Enabled == 1 && t.Interval > 0 && len(t.Config) != 0
}

const removalTaskSelect = `SELECT t.ID,COALESCE(t.NAME,''),COALESCE(t.ACTION,0),COALESCE(t.INTERVAL,0),COALESCE(t.ENABLED,0),COALESCE(t.SAMEDATA,0),COALESCE(t.ONLY_NASTOOL,0),COALESCE(CAST(d.ID AS TEXT),''),COALESCE(d.NAME,''),COALESCE(d.TYPE,''),COALESCE(NULLIF(t.CONFIG,''),'{}') FROM TORRENT_REMOVE_TASK t LEFT JOIN DOWNLOADER d ON d.ID=t.DOWNLOADER`

func removalTasks(ctx context.Context, db subscriptionRowReader, id int64) ([]removalTask, error) {
	query := removalTaskSelect
	var args []any
	if id != 0 {
		query += " WHERE t.ID=?"
		args = append(args, id)
	}
	rows, err := db.QueryContext(ctx, query+" ORDER BY t.NAME,t.ID", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []removalTask{}
	for rows.Next() {
		var t removalTask
		var raw string
		if err := rows.Scan(&t.ID, &t.Name, &t.Action, &t.Interval, &t.Enabled, &t.SameData, &t.OnlyNastool, &t.Downloader, &t.ClientName, &t.ClientType, &raw); err != nil {
			return nil, err
		}
		d := json.NewDecoder(strings.NewReader(raw))
		d.UseNumber()
		if d.Decode(&t.Config) != nil || t.Config == nil || d.Decode(new(any)) != io.EOF {
			return nil, errors.New("自动删种条件损坏")
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func removalList(raw string) []string {
	result := []string{}
	for _, v := range strings.Split(raw, ";") {
		if v != "" {
			result = append(result, v)
		}
	}
	return result
}

func removalNumber(raw string) (int64, error) {
	if raw == "" || strings.Trim(raw, "0123456789") != "" {
		return 0, errors.New("数值无效")
	}
	return strconv.ParseInt(raw, 10, 64)
}

func parseRemovalTask(in map[string]any, kind string) (removalTask, error) {
	t := removalTask{Name: text(in["name"]), Downloader: text(in["downloader"]), ClientType: kind}
	if strings.TrimSpace(t.Name) == "" {
		return t, errors.New("名称参数不合法")
	}
	n, err := removalNumber(text(in["action"]))
	if err != nil || n < 1 || n > 3 {
		return t, errors.New("动作参数不合法")
	}
	t.Action = int(n)
	t.Interval, err = removalNumber(text(in["interval"]))
	if err != nil || t.Interval > math.MaxInt64/60 {
		return t, errors.New("运行间隔参数不合法")
	}
	for _, p := range []struct {
		key, msg string
		out      *int
	}{{"enabled", "状态", &t.Enabled}, {"samedata", "处理辅种", &t.SameData}, {"onlynastool", "仅处理NASTOOL添加种子", &t.OnlyNastool}} {
		n, e := removalNumber(text(in[p.key]))
		if e != nil || n > 1 {
			return t, errors.New(p.msg + "参数不合法")
		}
		*p.out = int(n)
	}
	rawRatio := defaultString(text(in["ratio"]), "0")
	ratio, e := strconv.ParseFloat(rawRatio, 64)
	if e != nil || strings.Trim(rawRatio, "0123456789.") != "" || math.IsInf(ratio, 0) || ratio < 0 {
		return t, errors.New("分享率参数不合法")
	}
	// FormatFloat uses round-to-even on the actual binary float, as Python round does.
	rounded, _ := strconv.ParseFloat(strconv.FormatFloat(ratio, 'f', 2, 64), 64)
	c := map[string]any{"ratio": rounded, "savepath_key": in["savepath_key"], "tracker_key": in["tracker_key"], "tags": removalList(text(in["tags"])), "qb_state": []string{}, "qb_category": []string{}, "tr_state": []string{}, "tr_error_key": ""}
	for _, p := range []struct{ key, msg string }{{"seeding_time", "做种时间"}, {"upload_avs", "平均上传速度"}} {
		n, e := removalNumber(defaultString(text(in[p.key]), "0"))
		if e != nil {
			return t, errors.New(p.msg + "参数不合法")
		}
		c[p.key] = n
	}
	bounds := []int64{}
	if s := text(in["size"]); s != "" {
		parts := strings.Split(s, "-")
		if len(parts) != 2 {
			return t, errors.New("种子大小参数不合法")
		}
		for _, p := range parts {
			n, e := removalNumber(p)
			if e != nil {
				return t, errors.New("种子大小参数不合法")
			}
			bounds = append(bounds, n)
		}
	}
	c["size"] = bounds
	var key, states string
	switch kind {
	case "qbittorrent":
		key, states = "qb_state", "downloading stalledDL uploading stalledUP error pausedDL pausedUP stoppedDL stoppedUP missingFiles checkingDL checkingUP checkingResumeData forcedDL queuedDL forcedUP queuedUP allocating metaDL moving unknown"
		c["qb_category"] = removalList(text(in["qb_category"]))
	case "transmission":
		key, states = "tr_state", "downloading seeding download_pending seed_pending checking check_pending stopped"
		c["tr_error_key"] = in["tr_error_key"]
	default:
		return t, errors.New("请选择 qBittorrent 或 Transmission 下载器")
	}
	selected := removalList(text(in[key]))
	for _, state := range selected {
		if !slices.Contains(strings.Fields(states), state) {
			return t, errors.New("种子状态参数不合法")
		}
	}
	c[key] = selected
	if _, err := removalrule.Compile(c); err != nil {
		return t, errors.New("种子筛选条件无效")
	}
	t.Config = c
	return t, nil
}

func isRemovalManagement(cmd string) bool {
	return cmd == readRemovalTasks || cmd == saveRemovalTask || cmd == deleteRemovalTask
}

func manageRemovalTasks(ctx context.Context, path, cmd string, in map[string]any) (map[string]any, error) {
	s := subscriptionService{databasePath: (config.Application{Path: path}).UserDatabasePath()}
	var db *sql.DB
	var err error
	if cmd == readRemovalTasks {
		db, err = s.openNativeSubscriptionDatabase(ctx)
	} else {
		db, err = s.openNativeSubscriptionWriteDatabase()
	}
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	response := map[string]any{"code": 0}
	reject := func(msg string) (map[string]any, error) { return map[string]any{"code": 1, "msg": msg}, nil }
	var id int64
	if raw := text(in["tid"]); raw != "" {
		id, err = removalNumber(raw)
		if err != nil || id == 0 {
			return reject("任务编号无效")
		}
	}
	if expected, ok := in["previous"].(string); ok && cmd != readRemovalTasks {
		current, e := removalTasks(ctx, tx, id)
		if e != nil {
			return nil, e
		}
		if id == 0 || len(current) != 1 || expected != bus.Hash(current[0]) {
			return reject("规则已变更，请刷新后重试")
		}
	}
	switch cmd {
	case readRemovalTasks:
		rows, e := removalTasks(ctx, tx, id)
		if e != nil {
			return nil, e
		}
		if in["revisions"] == true {
			stamps := map[string]string{}
			for _, t := range rows {
				stamps[strconv.FormatInt(t.ID, 10)] = bus.Hash(t)
			}
			response["revisions"] = stamps
		}
		if id != 0 && len(rows) > 0 {
			response["detail"] = rows[0]
		} else {
			detail := map[string]removalTask{}
			for _, row := range rows {
				detail[strconv.FormatInt(row.ID, 10)] = row
			}
			response["detail"] = detail
		}
	case deleteRemovalTask:
		if id == 0 {
			return reject("任务编号无效")
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM TORRENT_REMOVE_TASK WHERE ID=?", id); err != nil {
			return nil, err
		}
	case saveRemovalTask:
		var kind string
		err = tx.QueryRowContext(ctx, "SELECT TYPE FROM DOWNLOADER WHERE ID=?", text(in["downloader"])).Scan(&kind)
		if errors.Is(err, sql.ErrNoRows) {
			return reject("下载器不存在")
		}
		if err != nil {
			return nil, err
		}
		task, e := parseRemovalTask(in, kind)
		if e != nil {
			return reject(e.Error())
		}
		body, e := json.Marshal(task.Config)
		if e != nil {
			return nil, e
		}
		args := []any{task.Name, task.Action, task.Interval, task.Enabled, task.SameData, task.OnlyNastool, task.Downloader, string(body)}
		if id != 0 {
			result, e := tx.ExecContext(ctx, `UPDATE TORRENT_REMOVE_TASK SET NAME=?,ACTION=?,INTERVAL=?,ENABLED=?,SAMEDATA=?,ONLY_NASTOOL=?,DOWNLOADER=?,CONFIG=? WHERE ID=?`, append(args, id)...)
			if e != nil {
				return nil, e
			}
			n, e := result.RowsAffected()
			if e != nil {
				return nil, e
			}
			if n != 1 {
				return reject("任务已不存在")
			}
		} else if _, err = tx.ExecContext(ctx, `INSERT INTO TORRENT_REMOVE_TASK(NAME,ACTION,INTERVAL,ENABLED,SAMEDATA,ONLY_NASTOOL,DOWNLOADER,CONFIG) VALUES(?,?,?,?,?,?,?,?)`, args...); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("未知自动删种操作")
	}
	return response, tx.Commit()
}

func RemovalTasksCommand(ctx context.Context, path, cmd string, in io.Reader, out io.Writer) error {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	reply, err := removalAction(ctx, path, cmd, fields, nil)
	if err != nil && reply == nil {
		return err
	}
	return json.NewEncoder(out).Encode(reply)
}

func removalAction(ctx context.Context, path, cmd string, fields map[string]any, transport http.RoundTripper) (map[string]any, error) {
	if cmd == previewRemoval || cmd == executeRemoval {
		return removalRuntime(ctx, path, cmd, fields, transport)
	}
	return manageRemovalTasks(ctx, path, cmd, fields)
}

func (api configurationAPI) removalResponse(w http.ResponseWriter, r *http.Request, cmd string, fields map[string]any, form bool, transport http.RoundTripper) {
	reply, err := removalAction(r.Context(), api.path, cmd, fields, transport)
	if err != nil && reply == nil {
		writeAPIError(w, 500, 500, "无法读写自动删种任务")
		return
	}
	if form {
		code, msg := reply["code"], text(reply["msg"])
		delete(reply, "code")
		delete(reply, "msg")
		reply = map[string]any{"code": code, "success": code == 0, "message": msg, "data": reply}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, reply)
}

func (api configurationAPI) removalForm(cmd string, requireID bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !api.requireAdministrator(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		if err := r.ParseMultipartForm(256 << 10); err != nil && !errors.Is(err, http.ErrNotMultipart) {
			writeAPIError(w, 400, 400, "任务表单无效")
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		fields := map[string]any{}
		if cmd != readRemovalTasks || requireID {
			for key := range r.PostForm {
				fields[key] = r.PostForm.Get(key)
			}
		}
		if requireID {
			if n, err := removalNumber(text(fields["tid"])); err != nil || n == 0 {
				writeAPIError(w, 400, 400, "任务编号无效")
				return
			}
		}
		if cmd == saveRemovalTask {
			for _, key := range strings.Fields("name action interval enabled samedata onlynastool") {
				if !r.PostForm.Has(key) {
					writeAPIError(w, 400, 400, "缺少自动删种任务参数")
					return
				}
			}
		}
		api.removalResponse(w, r, cmd, fields, true, nil)
	}
}
