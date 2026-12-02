package httpserver

import "net/http"

// Only the standalone service owns this process. In a mixed installation
// the existing gateway forwards maintenance to the owner of the classic jobs.
func registerSystemMaintenance(mux *http.ServeMux, commands map[string]http.HandlerFunc, auth *nativeAuthentication, request func(bool) error) {
	for _, op := range []struct {
		path, cmd string
		update    bool
	}{
		{"/api/v1/system/restart", "restart", false},
		{"/api/v1/system/update", "update_system", true},
	} {
		handle := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if !(configurationAPI{authentication: auth}).requireAdministrator(w, r) {
				return
			}
			if request == nil {
				writeAPIError(w, http.StatusServiceUnavailable, 503, "当前进程未接管系统维护")
				return
			}
			code, message := 0, ""
			if err := request(op.update); err != nil {
				code, message = 1, err.Error()
			}
			if r.URL.Path == "/do" {
				body := map[string]any{"code": code}
				if message != "" {
					body["msg"] = message
				}
				writeJSON(w, 200, body)
				return
			}
			writeJSON(w, 200, map[string]any{"code": code, "success": code == 0, "message": message, "data": map[string]any{}})
		}
		mux.HandleFunc("POST "+op.path, handle)
		commands[op.cmd] = handle
	}
}
