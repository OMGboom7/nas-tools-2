package httpserver

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/builtinindexer"
	"github.com/0xforee/nas-tools/backend/internal/indexercatalog"
	"github.com/0xforee/nas-tools/backend/internal/regexcompat"
)

const brushEligibleSite = "instr(COALESCE(INCLUDE,''),'S')>0 AND COALESCE(COOKIE,'')<>'' AND COALESCE(RSSURL,'')<>''"

var errBrushNotEligible = errors.New("当前未满足刷流站龄条件")
var errBrushChanged = errors.New("新建请求已使用，或站点、下载器配置已变更")

type brushCreateRequest struct {
	Key    string            `json:"key"`
	Fields map[string]string `json:"fields"`
}

func (r *nativeBrushRunner) editor(w http.ResponseWriter, req *http.Request, db *sql.DB) {
	ctx := req.Context()
	var data any
	var err error
	switch {
	case req.Method == http.MethodPost:
		var create brushCreateRequest
		if !decodeServiceRequest(w, req, &create, "新建刷流任务参数无效") {
			return
		}
		data, err = r.createTask(ctx, db, create)
	case req.PathValue("id") != "":
		var id int64
		if id, err = brushTaskID(req.PathValue("id")); err == nil {
			data, err = brushHistory(ctx, db, id)
		}
	default:
		data, err = r.editorOptions(ctx, db)
	}
	if err != nil {
		switch {
		case errors.Is(err, errBrushTaskInput):
			writeAPIError(w, 400, 400, err.Error())
		case errors.Is(err, errBrushNotEligible):
			writeAPIError(w, 403, 403, err.Error())
		case errors.Is(err, errBrushChanged):
			writeAPIError(w, 409, 409, err.Error())
		case errors.Is(err, sql.ErrNoRows):
			writeAPIError(w, 404, 404, "刷流任务不存在")
		default:
			writeAPIError(w, 500, 500, "刷流任务数据读写失败")
		}
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": data})
}

type brushChoice struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Promotions []string `json:"promotions,omitempty"`
}

func (r *nativeBrushRunner) editorOptions(ctx context.Context, db *sql.DB) (map[string]any, error) {
	eligibility, err := manageBrushTasks(ctx, r.path, "brushtask_enable", nil)
	if err != nil {
		return nil, err
	}
	catalog, _ := indexercatalog.Load(r.catalog)
	sites := []brushChoice{}
	rows, err := db.QueryContext(ctx, "SELECT ID,COALESCE(NAME,''),COALESCE(NULLIF(SIGNURL,''),RSSURL) FROM CONFIG_SITE WHERE "+brushEligibleSite+" ORDER BY CAST(PRI AS INTEGER),ID")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s brushChoice
		var origin string
		if err := rows.Scan(&s.ID, &s.Name, &origin); err != nil {
			return nil, err
		}
		rules, _ := subscriptionDetailRules(catalog, origin)
		for _, key := range []string{"FREE", "2XFREE", "HR"} {
			var paths []string
			if json.Unmarshal(rules[key], &paths) == nil && len(paths) > 0 {
				s.Promotions = append(s.Promotions, key)
			}
		}
		if _, ok := builtinindexer.MTeamFeedOrigin(origin); ok {
			s.Promotions = []string{"FREE", "2XFREE"}
		}
		sites = append(sites, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	clients := []brushChoice{}
	rows, err = db.QueryContext(ctx, "SELECT ID,COALESCE(NAME,'') FROM DOWNLOADER ORDER BY ID")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d brushChoice
		if err := rows.Scan(&d.ID, &d.Name); err != nil {
			return nil, err
		}
		clients = append(clients, d)
	}
	return map[string]any{"eligible": eligibility["isBeyondOneMonth"], "sites": sites, "downloaders": clients}, rows.Err()
}

func (r *nativeBrushRunner) createTask(ctx context.Context, db *sql.DB, q brushCreateRequest) (int64, error) {
	key, err := hex.DecodeString(q.Key)
	if err != nil || len(key) != 16 {
		return 0, errBrushTaskInput
	}
	fields, err := q.validatedFields()
	if err != nil {
		return 0, err
	}
	eligibility, err := manageBrushTasks(ctx, r.path, "brushtask_enable", nil)
	if err != nil {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS GO_BRUSH_CREATE(request_key TEXT PRIMARY KEY,digest BLOB NOT NULL,task_id INTEGER NOT NULL)"); err != nil {
		return 0, err
	}
	body, _ := json.Marshal(q.Fields)
	digest := sha256.Sum256(body)
	var stored []byte
	var id int64
	err = tx.QueryRowContext(ctx, "SELECT digest,COALESCE(t.ID,0) FROM GO_BRUSH_CREATE c LEFT JOIN SITE_BRUSH_TASK t ON t.ID=c.task_id WHERE c.request_key=?", q.Key).Scan(&stored, &id)
	if err == nil {
		if id == 0 || string(stored) != string(digest[:]) {
			return 0, errBrushChanged
		}
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if eligibility["isBeyondOneMonth"] != true {
		return 0, errBrushNotEligible
	}
	var available bool
	err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM CONFIG_SITE WHERE ID=? AND "+brushEligibleSite+") AND EXISTS(SELECT 1 FROM DOWNLOADER WHERE ID=?)", q.Fields["site"], q.Fields["downloader"]).Scan(&available)
	if err != nil {
		return 0, err
	}
	if !available {
		return 0, errBrushChanged
	}
	if id, err = saveBrushTask(ctx, tx, fields); err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO GO_BRUSH_CREATE VALUES(?,?,?)", q.Key, digest[:], id); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (q brushCreateRequest) validatedFields() (map[string]any, error) {
	f := q.Fields
	out := map[string]any{}
	for key, v := range f {
		var err error
		switch key {
		case "name", "site", "downloader", "interval", "state", "rssurl", "savepath", "label":
		case "transfer", "sendmessage", "free_limit_speed", "free_ddl_delete":
			if v != "Y" && v != "N" {
				err = errBrushTaskInput
			}
		case "free":
			if v != "" && v != "FREE" && v != "2XFREE" {
				err = errBrushTaskInput
			}
		case "hr":
			if v != "" && v != "HR" {
				err = errBrushTaskInput
			}
		case "include", "exclude":
			if v != "" {
				_, err = regexcompat.Compile(v, 0)
			}
		case "up_limit", "dl_limit", "dlcount", "current_site_count", "current_site_dlcount", "upspeed", "downspeed":
			if v != "" {
				_, err = strconv.ParseUint(v, 10, 63)
			}
		case "totalsize":
			if v != "" {
				x, e := strconv.ParseFloat(v, 64)
				if e != nil || math.IsNaN(x) || x < 0 || x*(1<<30) >= float64(math.MaxInt64-5*(1<<30)) {
					err = errBrushTaskInput
				}
			}
		case "torrent_size", "peercount", "pubdate":
			_, err = brushMeasure(v, key, 0)
		case "seedtime", "seedratio", "seedsize", "dltime", "avg_upspeed", "iatime":
			if v != "" && v != "#" {
				want := "gt#"
				if key == "avg_upspeed" {
					want = "lt#"
				}
				_, err = brushMeasure(v, key, 0)
				if !strings.HasPrefix(v, want) {
					err = errBrushTaskInput
				}
			}
		case "frac_before_range", "frac_before_percent", "frac_after_range":
			out[key] = v
			continue
		default:
			return nil, errBrushTaskInput
		}
		if err != nil {
			return nil, fmt.Errorf("%w (%s)", errBrushTaskInput, key)
		}
		out["brushtask_"+key] = v
	}
	if f["current_site_dlcount"] != "" && f["current_site_count"] == "" {
		return nil, fmt.Errorf("%w，请填写站点任务总数", errBrushTaskInput)
	}
	fraction := brushFractionRule{Ranges: f["frac_before_range"], Ratios: f["frac_before_percent"], After: f["frac_after_range"]}
	if fraction != (brushFractionRule{}) {
		if _, err := fraction.targetSize(0); err != nil {
			return nil, fmt.Errorf("%w，请检查部分下载的范围与比例", errBrushTaskInput)
		}
	}
	return out, nil
}

func brushHistory(ctx context.Context, db *sql.DB, id int64) ([]map[string]any, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var present int
	if err = tx.QueryRowContext(ctx, "SELECT 1 FROM SITE_BRUSH_TASK WHERE ID=?", id).Scan(&present); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT ID,COALESCE(TORRENT_NAME,''),COALESCE(TORRENT_SIZE,''),CASE COALESCE(DOWNLOAD_ID,'') WHEN '0' THEN 'removed' WHEN '' THEN 'unknown' ELSE 'active' END,COALESCE(FREE_DEADLINE,''),COALESCE(LST_MOD_DATE,'') FROM SITE_BRUSH_TORRENTS WHERE TASK_ID=? ORDER BY LST_MOD_DATE DESC,ID DESC LIMIT 300`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var key, name, size, state, deadline, modified string
		if err := rows.Scan(&key, &name, &size, &state, &deadline, &modified); err != nil {
			return nil, err
		}
		result = append(result, map[string]any{"id": key, "name": name, "size": brushFileSize(size), "state": state, "deadline": deadline, "modified": modified})
	}
	return result, rows.Err()
}
