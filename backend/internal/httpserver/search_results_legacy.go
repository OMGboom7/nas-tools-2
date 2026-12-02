package httpserver

import (
	"net/http"

	"github.com/0xforee/nas-tools/backend/internal/searchresults"
)

// The classic client reads the installation's saved results. The React search
// continues to use its per-account resource cache and opaque download IDs.
func savedSearchResults(auth *nativeAuthentication, path string, standalone bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if auth == nil {
			writeAPIError(w, 503, 503, "搜索结果暂不可用，请重试")
			return
		}
		if standalone {
			if !allowClassicSearch(w, r, auth) {
				return
			}
		} else if _, err := auth.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
			writeAPIError(w, 401, 401, "登录状态无效或已过期")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		page, err := searchresults.SavedPage(r.Context(), path)
		code, msg := 0, ""
		if err != nil {
			code, msg = -1, "搜索结果暂不可用，请重试"
			page = map[string]any{"total": 0, "result": map[string]any{}}
		}
		if r.URL.Path == "/do" {
			page["code"] = code
			if msg != "" {
				page["msg"] = msg
			}
			writeJSON(w, 200, page)
			return
		}
		writeJSON(w, 200, map[string]any{"code": code, "message": msg, "success": err == nil, "data": page})
	}
}
