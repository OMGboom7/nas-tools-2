package httpserver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
)

var errBrushTaskInput = errors.New("刷流任务参数无效")
var brushForms = map[string]string{"update": "add_brushtask", "delete": "del_brushtask", "info": "brushtask_detail", "list": "brushtask_list", "torrents": "list_brushtask_torrents", "run": "run_brushtask"}

func brushManagementAction(action string) bool {
	switch action {
	case "add_brushtask", "del_brushtask", "brushtask_detail", "brushtask_list", "list_brushtask_torrents", "update_brushtask_state", "brushtask_enable":
		return true
	}
	return false
}
func brushTaskID(v any) (int64, error) {
	id, err := strconv.ParseInt(text(v), 10, 64)
	if err != nil || id <= 0 {
		return 0, errBrushTaskInput
	}
	return id, nil
}

// Retain the flat scalar dictionary syntax read by both existing Python
// releases and brushRuleFields, including None and backslashes in patterns.
func brushStoredRule(in map[string]any, fields string) (string, error) {
	var entries []string
	for _, pair := range strings.Fields(fields) {
		key, field, _ := strings.Cut(pair, ":")
		var raw string
		switch v := in[field].(type) {
		case nil:
			raw = "None"
		case string, json.Number:
			b, err := json.Marshal(v)
			if err != nil {
				return "", err
			}
			raw = string(b)
		case bool:
			if v {
				raw = "True"
			} else {
				raw = "False"
			}
		default:
			return "", errBrushTaskInput
		}
		entries = append(entries, strconv.Quote(key)+": "+raw)
	}
	return "{" + strings.Join(entries, ", ") + "}", nil
}

func saveBrushTask(ctx context.Context, tx *sql.Tx, in map[string]any) (int64, error) {
	name := text(in["brushtask_name"])
	if strings.TrimSpace(name) == "" {
		return 0, errBrushTaskInput
	}
	site, err := brushTaskID(in["brushtask_site"])
	if err != nil {
		return 0, err
	}
	client, err := brushTaskID(in["brushtask_downloader"])
	if err != nil {
		return 0, err
	}
	state := text(in["brushtask_state"])
	if state != "Y" && state != "S" && state != "N" {
		return 0, errBrushTaskInput
	}
	interval := text(in["brushtask_interval"])
	if interval != "" {
		if _, err := brushRSSSchedule(interval, time.Local); err != nil {
			return 0, errBrushTaskInput
		}
	}
	rss, err := brushStoredRule(in, "free:brushtask_free hr:brushtask_hr size:brushtask_torrent_size include:brushtask_include exclude:brushtask_exclude dlcount:brushtask_dlcount current_site_count:brushtask_current_site_count current_site_dlcount:brushtask_current_site_dlcount peercount:brushtask_peercount pubdate:brushtask_pubdate upspeed:brushtask_upspeed downspeed:brushtask_downspeed")
	if err != nil {
		return 0, err
	}
	remove, err := brushStoredRule(in, "time:brushtask_seedtime ratio:brushtask_seedratio uploadsize:brushtask_seedsize dltime:brushtask_dltime avg_upspeed:brushtask_avg_upspeed iatime:brushtask_iatime")
	if err != nil {
		return 0, err
	}
	fraction, err := brushStoredRule(in, "frac_before_range:frac_before_range frac_before_percent:frac_before_percent frac_after_range:frac_after_range")
	if err != nil {
		return 0, err
	}
	cols := strings.Fields("NAME SITE DOWNLOADER STATE INTEVAL RSS_RULE REMOVE_RULE FRACTION_RULE LST_MOD_DATE")
	args := []any{name, site, client, state, interval, rss, remove, fraction, time.Now().Format(time.DateTime)}
	for _, pair := range strings.Fields("FREELEECH:free RSSURL:rssurl SEED_SIZE:totalsize LABEL:label UP_LIMIT:up_limit DL_LIMIT:dl_limit SAVEPATH:savepath") {
		col, key, _ := strings.Cut(pair, ":")
		cols = append(cols, col)
		args = append(args, in["brushtask_"+key])
	}
	for _, pair := range strings.Fields("TRANSFER:transfer SENDMESSAGE:sendmessage BRUSHTASK_FREE_LIMIT_SPEED:free_limit_speed BRUSHTASK_FREE_DDL_DELETE:free_ddl_delete") {
		col, key, _ := strings.Cut(pair, ":")
		v := "N"
		if truthy(in["brushtask_"+key]) || in["brushtask_"+key] == "Y" {
			v = "Y"
		}
		cols = append(cols, col)
		args = append(args, v)
	}
	if text(in["brushtask_id"]) == "" {
		result, err := tx.ExecContext(ctx, "INSERT INTO SITE_BRUSH_TASK("+strings.Join(cols, ",")+",DOWNLOAD_COUNT,REMOVE_COUNT,DOWNLOAD_SIZE,UPLOAD_SIZE) VALUES("+strings.Repeat("?,", len(cols))+"0,0,0,0)", args...)
		if err != nil {
			return 0, err
		}
		return result.LastInsertId()
	}
	id, err := brushTaskID(in["brushtask_id"])
	if err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, "UPDATE SITE_BRUSH_TASK SET "+strings.Join(cols, "=?,")+"=? WHERE ID=?", append(args, id)...)
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return 0, sql.ErrNoRows
	}
	return id, err
}

func brushFileSize(v any) string {
	n, err := strconv.ParseFloat(text(v), 64)
	if err != nil || n < 0 {
		return ""
	}
	unit := "B"
	for _, u := range []string{"K", "M", "G", "T"} {
		if n < 1024 {
			break
		}
		n /= 1024
		unit = u
	}
	s := strconv.FormatFloat(math.RoundToEven(n*100)/100, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s + unit
}

// The old page iterates the ID-keyed object in site-priority order.
type brushTaskList []map[string]any

func (items brushTaskList) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, item := range items {
		if i != 0 {
			out.WriteByte(',')
		}
		body, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		out.WriteString(strconv.Quote(text(item["id"])))
		out.WriteByte(':')
		out.Write(body)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

func readBrushTasks(ctx context.Context, tx *sql.Tx, id int64) (brushTaskList, error) {
	query := `SELECT t.*,s.NAME AS SITE_NAME,s.COOKIE AS SITE_COOKIE,s.NOTE AS SITE_NOTE,s.SIGNURL AS SITE_SIGN,s.RSSURL AS SITE_RSS,d.NAME AS CLIENT_NAME,
 (SELECT COALESCE(SUM(CAST(h.TORRENT_SIZE AS INTEGER)),0) FROM SITE_BRUSH_TORRENTS h WHERE h.TASK_ID=CAST(t.ID AS TEXT) AND h.DOWNLOAD_ID<>'0') AS ACTIVE_SIZE
 FROM SITE_BRUSH_TASK t JOIN CONFIG_SITE s ON s.ID=t.SITE LEFT JOIN DOWNLOADER d ON d.ID=t.DOWNLOADER`
	var args []any
	if id != 0 {
		query += " WHERE t.ID=?"
		args = append(args, id)
	}
	rows, err := tx.QueryContext(ctx, query+" ORDER BY CAST(s.PRI AS INTEGER),t.ID", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items, err := scanDatabaseRows(rows)
	if err != nil {
		return nil, err
	}
	out := make(brushTaskList, 0, len(items))
	for _, row := range items {
		item := map[string]any{}
		for _, key := range strings.Fields("id name label up_limit dl_limit savepath state downloader seed_size download_count remove_count lst_mod_date") {
			item[key] = row[strings.ToUpper(key)]
		}
		for _, key := range strings.Fields("transfer sendmessage brushtask_free_limit_speed brushtask_free_ddl_delete") {
			item[key] = row[strings.ToUpper(key)] == "Y"
		}
		for _, key := range strings.Fields("rss_rule remove_rule fraction_rule") {
			src := text(row[strings.ToUpper(key)])
			v, err := brushRuleFields(src)
			if err != nil {
				return nil, err
			}
			item[key] = v
			if key != "remove_rule" {
				item[key+"_source"] = src
			}
			if key == "fraction_rule" && src == "" {
				item[key] = ""
			}
		}
		item["site"], item["site_id"], item["interval"], item["free"], item["downloader_name"] = row["SITE_NAME"], row["SITE"], row["INTEVAL"], row["FREELEECH"], row["CLIENT_NAME"]
		item["total_size"] = math.RoundToEven(number(row["ACTIVE_SIZE"])/(1<<30)*10) / 10
		item["rss_url_show"], item["rss_url"] = row["RSSURL"], row["RSSURL"]
		if text(item["rss_url"]) == "" {
			item["rss_url"] = row["SITE_RSS"]
		}
		item["cookie"] = row["SITE_COOKIE"]
		var note map[string]any
		if raw := text(row["SITE_NOTE"]); raw != "" {
			if err := json.Unmarshal([]byte(raw), &note); err != nil {
				return nil, err
			}
		}
		item["ua"] = note["ua"]
		item["site_url"] = ""
		u, err := url.Parse(defaultString(text(row["SITE_SIGN"]), text(row["SITE_RSS"])))
		if raw := defaultString(text(row["SITE_SIGN"]), text(row["SITE_RSS"])); raw != "" && !strings.HasPrefix(raw, "http") {
			item["site_url"] = "http://" + raw
		} else if err == nil && u.Host != "" {
			item["site_url"] = u.Scheme + "://" + u.Host
		}
		item["download_size"], item["upload_size"] = brushFileSize(row["DOWNLOAD_SIZE"]), brushFileSize(row["UPLOAD_SIZE"])
		out = append(out, item)
	}
	return out, nil
}

func manageBrushTasks(ctx context.Context, path, action string, in map[string]any) (map[string]any, error) {
	if !brushManagementAction(action) {
		return nil, errBrushTaskInput
	}
	if action == "brushtask_enable" {
		cfg, err := config.NewStore(path).Snapshot()
		if err != nil {
			return nil, err
		}
		enabled := truthy(objectValue(cfg["pt"])["force_enable_brush"])
		if !enabled {
			var buf bytes.Buffer
			if err := StatisticsReadCommand(ctx, path, "", "min_join_date", strings.NewReader("{}"), &buf); err != nil {
				return nil, err
			}
			var value struct{ Data string }
			if err = json.Unmarshal(buf.Bytes(), &value); err != nil {
				return nil, err
			}
			day, err := time.ParseInLocation(time.DateOnly, value.Data, time.Local)
			enabled = err == nil && day.Before(time.Now().AddDate(0, 0, -30))
		}
		return map[string]any{"code": 0, "isBeyondOneMonth": enabled}, nil
	}
	s := subscriptionService{databasePath: (config.Application{Path: path}).UserDatabasePath()}
	var db *sql.DB
	var err error
	switch action {
	case "brushtask_list", "brushtask_detail", "list_brushtask_torrents":
		db, err = s.openNativeSubscriptionDatabase(ctx)
	default:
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
	result := map[string]any{"code": 0}
	switch action {
	case "brushtask_list", "brushtask_detail":
		var id int64
		if action == "brushtask_detail" && text(in["id"]) != "" {
			id, err = brushTaskID(in["id"])
			if err != nil {
				return nil, err
			}
		}
		items, err := readBrushTasks(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if action == "brushtask_list" {
			result["tasks"] = items
		} else if id == 0 {
			result["task"] = items
		} else if len(items) == 1 {
			result["task"] = items[0]
		} else {
			result["code"] = 1
			result["task"] = map[string]any{}
		}
	case "list_brushtask_torrents":
		id, err := brushTaskID(in["id"])
		if err != nil {
			return nil, err
		}
		items, err := querySubscriptionRows(ctx, tx, "SITE_BRUSH_TORRENTS", " WHERE TASK_ID=? ORDER BY LST_MOD_DATE DESC,ID DESC LIMIT 300", id)
		if err != nil {
			return nil, err
		}
		if len(items) > 0 {
			result["data"] = items
		} else {
			result["code"] = 1
			result["msg"] = "未下载种子或未获取到种子明细"
		}
	case "add_brushtask":
		id, err := saveBrushTask(ctx, tx, in)
		if err != nil {
			return nil, err
		}
		result["id"] = id
	case "del_brushtask":
		id, err := brushTaskID(in["id"])
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM SITE_BRUSH_TASK WHERE ID=?", id); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM SITE_BRUSH_TORRENTS WHERE TASK_ID=?", id); err != nil {
			return nil, err
		}
	case "update_brushtask_state":
		if in["state"] == nil {
			result["msg"] = ""
			break
		}
		state := "N"
		if text(in["state"]) == "Y" {
			state = "Y"
		}
		ids, ok := in["ids"].([]any)
		if in["ids"] != nil && !ok {
			return nil, errBrushTaskInput
		}
		if len(ids) == 0 {
			_, err = tx.ExecContext(ctx, "UPDATE SITE_BRUSH_TASK SET STATE=?", state)
		} else {
			for _, v := range ids {
				id, e := brushTaskID(v)
				if e != nil {
					return nil, e
				}
				if _, err = tx.ExecContext(ctx, "UPDATE SITE_BRUSH_TASK SET STATE=? WHERE ID=?", state, id); err != nil {
					return nil, err
				}
			}
		}
		if err != nil {
			return nil, err
		}
		result["msg"] = ""
	}
	return result, tx.Commit()
}

func decodeBrushFields(in io.Reader) (map[string]any, error) {
	var values map[string]any
	data, err := io.ReadAll(io.LimitReader(in, (256<<10)+1))
	if err != nil || len(data) > 256<<10 {
		return nil, errBrushTaskInput
	}
	if len(data) == 0 {
		return map[string]any{}, nil
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if d.Decode(&values) != nil || d.Decode(new(any)) != io.EOF {
		return nil, errBrushTaskInput
	}
	return values, nil
}

func BrushTasksCommand(ctx context.Context, path, action string, in io.Reader, out io.Writer) error {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	result, err := manageBrushTasks(ctx, path, action, fields)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}

func (r *nativeBrushRunner) taskResponse(w http.ResponseWriter, req *http.Request, action string, fields map[string]any, form bool) {
	result, err := manageBrushTasks(req.Context(), r.path, action, fields)
	if err != nil {
		switch {
		case errors.Is(err, errBrushTaskInput):
			writeAPIError(w, 400, 400, errBrushTaskInput.Error())
		case errors.Is(err, sql.ErrNoRows):
			writeAPIError(w, 404, 404, "刷流任务不存在")
		default:
			writeAPIError(w, 500, 500, "无法读取或保存刷流任务")
		}
		return
	}
	if form {
		code, msg := result["code"], text(result["msg"])
		delete(result, "code")
		delete(result, "msg")
		result = map[string]any{"code": code, "success": code == 0, "message": msg, "data": result}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, result)
}

func (r *nativeBrushRunner) taskForm(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if !(configurationAPI{authentication: r.auth}).requireAdministrator(w, req) {
			return
		}
		req.Body = http.MaxBytesReader(w, req.Body, 256<<10)
		if req.ParseForm() != nil {
			writeAPIError(w, 400, 400, errBrushTaskInput.Error())
			return
		}
		fields := map[string]any{}
		for k := range req.PostForm {
			fields[k] = req.PostForm.Get(k)
		}
		if action == "add_brushtask" {
			if err := parseBrushUpdateForm(fields); err != nil {
				writeAPIError(w, 400, 400, errBrushTaskInput.Error())
				return
			}
		}
		if action == "brushtask_detail" && text(fields["id"]) == "" {
			writeAPIError(w, 400, 400, errBrushTaskInput.Error())
			return
		}
		if action == "run_brushtask" {
			id, err := brushTaskID(fields["id"])
			if err != nil {
				writeAPIError(w, 400, 400, errBrushTaskInput.Error())
				return
			}
			n, err := r.run(req.Context(), id, nil)
			if err != nil {
				writeAPIError(w, 502, 502, "刷流扫描未完成")
				return
			}
			writeJSON(w, 200, map[string]any{"code": 0, "success": true, "message": "", "data": map[string]any{"count": n}})
			return
		}
		r.taskResponse(w, req, action, fields, true)
	}
}

// The React schedule editor only receives the display fields it needs. Old
// form clients retain their separate administrator-only configuration view.
func (r *nativeBrushRunner) schedules(w http.ResponseWriter, req *http.Request) {
	if !(configurationAPI{authentication: r.auth}).requireAdministrator(w, req) {
		return
	}
	ctx := req.Context()
	s := subscriptionService{databasePath: (config.Application{Path: r.path}).UserDatabasePath()}
	var db *sql.DB
	var err error
	if req.Method == http.MethodGet {
		db, err = s.openNativeSubscriptionDatabase(ctx)
	} else {
		db, err = s.openNativeSubscriptionWriteDatabase()
	}
	if err != nil {
		writeAPIError(w, 503, 503, "刷流任务数据库不可用")
		return
	}
	defer db.Close()
	switch req.Pattern {
	case "POST /api/v1/brush-tasks", "GET /api/v1/brush-tasks/options", "GET /api/v1/brush-tasks/{id}/history":
		r.editor(w, req, db)
		return
	}
	if req.Method == http.MethodPatch {
		var edit struct{ Interval, State, PreviousInterval, PreviousState *string }
		if !decodeServiceRequest(w, req, &edit, "刷流任务参数无效") {
			return
		}
		id, err := brushTaskID(req.PathValue("id"))
		if err != nil || edit.Interval == nil || edit.State == nil || edit.PreviousInterval == nil || edit.PreviousState == nil || (*edit.State != "Y" && *edit.State != "S" && *edit.State != "N") {
			writeAPIError(w, 400, 400, errBrushTaskInput.Error())
			return
		}
		interval := strings.TrimSpace(*edit.Interval)
		if interval != "" && interval != *edit.PreviousInterval {
			if _, err := brushRSSSchedule(interval, time.Local); err != nil {
				writeAPIError(w, 400, 400, "请填写分钟数或五字段 Cron 表达式")
				return
			}
		}
		result, err := db.ExecContext(ctx, `UPDATE SITE_BRUSH_TASK SET INTEVAL=?,STATE=?,LST_MOD_DATE=? WHERE ID=? AND COALESCE(INTEVAL,'')=? AND COALESCE(STATE,'')=?`, interval, *edit.State, time.Now().Format(time.DateTime), id, *edit.PreviousInterval, *edit.PreviousState)
		if err != nil {
			writeAPIError(w, 500, 500, "刷流任务保存失败")
			return
		}
		n, err := result.RowsAffected()
		if err != nil || n != 1 {
			writeAPIError(w, 409, 409, "任务已变更或删除，请刷新后重试")
			return
		}
		writeJSON(w, 200, map[string]any{"code": 0, "success": true})
		return
	}
	rows, err := db.QueryContext(ctx, `SELECT CAST(t.ID AS TEXT),COALESCE(t.NAME,''),COALESCE(s.NAME,''),COALESCE(d.NAME,''),COALESCE(t.STATE,''),COALESCE(t.INTEVAL,'') FROM SITE_BRUSH_TASK t LEFT JOIN CONFIG_SITE s ON s.ID=t.SITE LEFT JOIN DOWNLOADER d ON d.ID=t.DOWNLOADER ORDER BY CAST(s.PRI AS INTEGER),t.ID`)
	if err != nil {
		writeAPIError(w, 500, 500, "刷流任务读取失败")
		return
	}
	defer rows.Close()
	items := []map[string]string{}
	for rows.Next() {
		var id, name, site, client, state, interval string
		if err = rows.Scan(&id, &name, &site, &client, &state, &interval); err != nil {
			break
		}
		items = append(items, map[string]string{"id": id, "name": name, "site": site, "downloader": client, "state": state, "interval": interval})
	}
	if err != nil || rows.Err() != nil {
		writeAPIError(w, 500, 500, "刷流任务读取失败")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": items})
}

func parseBrushUpdateForm(fields map[string]any) error {
	for _, key := range strings.Fields("brushtask_name brushtask_site brushtask_interval brushtask_downloader brushtask_totalsize brushtask_state") {
		if text(fields[key]) == "" {
			return errBrushTaskInput
		}
	}
	for _, key := range strings.Fields("brushtask_site brushtask_interval brushtask_downloader brushtask_totalsize brushtask_torrent_size brushtask_dlcount brushtask_current_site_count brushtask_current_site_dlcount brushtask_peercount brushtask_seedsize brushtask_avg_upspeed brushtask_pubdate brushtask_upspeed brushtask_downspeed") {
		if v, ok := fields[key]; ok {
			n, err := strconv.ParseInt(text(v), 10, 64)
			if err != nil {
				return errBrushTaskInput
			}
			fields[key] = json.Number(strconv.FormatInt(n, 10))
		}
	}
	for _, key := range strings.Fields("brushtask_seedtime brushtask_seedratio brushtask_dltime brushtask_iatime") {
		if v, ok := fields[key]; ok {
			n, err := strconv.ParseFloat(text(v), 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				return errBrushTaskInput
			}
			fields[key] = json.Number(strconv.FormatFloat(n, 'g', -1, 64))
		}
	}
	return nil
}
