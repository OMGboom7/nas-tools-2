package httpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"
)

type taskProgressAPI struct {
	organizer *organizationAPI
	media     mediaSyncAPI
	login     *siteLoginAPI
	search    *searchActivity
	auth      *nativeAuthentication
}

func (api taskProgressAPI) poll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if api.auth == nil {
		writeAPIError(w, 503, 503, "任务进度不可用")
		return
	}
	if _, err := api.auth.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
		writeAPIError(w, 401, 401, "登录已过期")
		return
	}
	fields, err := classicFormFields(w, r)
	if err != nil {
		writeAPIError(w, 400, 400, "进度查询格式无效")
		return
	}
	var result map[string]any
	switch fields["type"] {
	case "search":
		owner, ok := classicSearchOwner(w, r, api.auth)
		if !ok {
			return
		}
		result = api.search.detail(owner)
	case "filetransfer":
		if !api.organizer.authorize(w, r) {
			return
		}
		result, err = api.organizer.progress.detail(r.Context(), api.organizer.records)
	case "sitecookie":
		owner, ok := api.login.actor(w, r, false)
		if !ok {
			return
		}
		result, err = api.login.progressDetail(r, owner)
	default:
		if _, ok := api.media.authorizeCompat(w, r); !ok {
			return
		}
		if fields["type"] != "mediasync" {
			writeAPIError(w, 501, 501, "该进度类型尚未迁移")
			return
		}
		result, err = api.media.legacyProgressDetail(r.Context())
	}
	if err != nil {
		writeAPIError(w, 503, 503, "读取任务进度失败")
		return
	}
	writeJSON(w, 200, result)
}
func (api taskProgressAPI) streamActivity(w http.ResponseWriter, r *http.Request, kind string) {
	if api.auth == nil {
		writeAPIError(w, 503, 503, "搜索进度不可用")
		return
	}
	owner := ""
	if kind == "filetransfer" {
		if !api.organizer.authorize(w, r) {
			return
		}
	} else {
		var ok bool
		owner, ok = classicSearchOwner(w, r, api.auth)
		if !ok {
			return
		}
	}
	f, ok := w.(http.Flusher)
	if !ok {
		writeAPIError(w, 503, 503, "当前连接不支持进度流")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	started := false
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		var detail map[string]any
		if kind == "filetransfer" {
			var err error
			detail, err = api.organizer.progress.detail(r.Context(), api.organizer.records)
			if err != nil {
				if !started {
					writeAPIError(w, 503, 503, "读取文件转移进度失败")
				}
				return
			}
		} else {
			detail = api.search.detail(owner)
		}
		payload, err := json.Marshal(detail)
		if err != nil {
			return
		}
		if _, err = fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
			return
		}
		f.Flush()
		started = true
		if detail["state"] != "idle" && detail["enable"] == false {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			claims, err := api.auth.service.VerifyToken(r.Header.Get("Authorization"))
			if err != nil {
				return
			}
			if kind == "filetransfer" {
				if !api.auth.service.IsAdministrator(claims.Username) {
					return
				}
				continue
			}
			user, err := api.auth.service.FindUser(r.Context(), claims.Username)
			if err != nil || fmt.Sprintf("%d:%s", user.ID, user.Name) != owner || !slices.Contains(user.Permissions, "资源搜索") {
				return
			}
		}
	}
}
