package httpserver

import (
	"net/http"
	"regexp"

	"strings"

	"github.com/0xforee/nas-tools/backend/internal/mediaarchive"
	"github.com/0xforee/nas-tools/backend/internal/pluginpage"
)

var pluginPageRecordIDPattern = regexp.MustCompile(`^[0-9]{1,30}$`)

var pluginPageDeleteConfirmation = map[string]string{
	"DoubanSync": "confirm", "DoubanRank": "confirm", "MovieRandom": "confirm",
	"MediaLibraryArchive": "typeRecordId",
}

type pluginPageRowAction struct {
	Proof        string `json:"proof,omitempty"`
	Type         string `json:"type"`
	RecordID     string `json:"recordId"`
	Confirmation string `json:"confirmation"`
}

type pluginPageTable struct {
	Columns    []string               `json:"columns"`
	Rows       [][]string             `json:"rows"`
	RowActions []*pluginPageRowAction `json:"rowActions"`
}

type pluginPageData struct {
	NextCursor         string            `json:"nextCursor,omitempty"`
	Title              string            `json:"title"`
	Sections           []string          `json:"sections"`
	Tables             []pluginPageTable `json:"tables"`
	ReadOnly           bool              `json:"readOnly"`
	ActionsOmitted     bool              `json:"actionsOmitted"`
	CanDeleteRecords   bool              `json:"canDeleteRecords"`
	DeleteConfirmation string            `json:"deleteConfirmation"`
}

type pluginPageActionRequest struct {
	Proof        string `json:"proof,omitempty"`
	RecordID     string `json:"recordId"`
	Confirmation string `json:"confirmation"`
}

func (s pluginService) pageHandler(id string) http.HandlerFunc {
	switch {
	case s.autoSub != nil && id == autoSubID:
		return func(w http.ResponseWriter, r *http.Request) { s.autoSub.page(w, r, s) }
	case s.disk != nil && id == diskID:
		return func(w http.ResponseWriter, r *http.Request) { s.disk.page(w, r, s) }
	case s.system != nil && id == helperID:
		return s.helperPage
	case s.iyuu != nil && id == "IYUUAutoSeed":
		return s.iyuuPartnerPage
	case s.nativeArchivePage(id):
		return s.serveArchivePage
	case s.nativeSubscriptionHistory(id):
		return func(w http.ResponseWriter, r *http.Request) { s.subscriptionHistoryPage(w, r, id) }
	case s.nativeTorrentRemover(id):
		return func(w http.ResponseWriter, r *http.Request) { s.serveTorrentRemoverPlugin(w, r, "page") }
	case s.nativeTorrentMark(id):
		return func(w http.ResponseWriter, r *http.Request) { s.serveTorrentMarkPlugin(w, r, "page") }
	case s.nativeSyncTimer(id):
		return func(w http.ResponseWriter, r *http.Request) { s.serveSyncTimerPlugin(w, r, "page") }
	case s.nativeAutoBackup(id):
		return func(w http.ResponseWriter, r *http.Request) { s.serveAutoBackupPlugin(w, r, "page") }
	case s.nativeCookieCloud(id):
		return func(w http.ResponseWriter, r *http.Request) { s.serveCookieCloudPlugin(w, r, "page") }
	case s.nativeSignin(id):
		return func(w http.ResponseWriter, r *http.Request) { s.serveSigninPlugin(w, r, "page") }
	case s.nativeMovieLike(id):
		return func(w http.ResponseWriter, r *http.Request) { s.serveMovieLikePlugin(w, r, "page") }
	case s.nativeMediaSyncDelete(id):
		return func(w http.ResponseWriter, r *http.Request) { s.serveMediaSyncDeletePlugin(w, r, "page") }
	case s.nativeSpeedLimiter(id):
		return func(w http.ResponseWriter, r *http.Request) { s.serveSpeedLimiterPlugin(w, r, "page") }
	case s.nativeEventWebhook(id):
		return func(w http.ResponseWriter, r *http.Request) { s.serveEventWebhookPlugin(w, r, "page") }
	case s.nativeMediaRefresh(id):
		return func(w http.ResponseWriter, r *http.Request) { s.serveMediaRefreshPlugin(w, r, "page") }
	case s.nativeLibrary(id):
		return func(w http.ResponseWriter, r *http.Request) { s.serveLibraryPlugin(w, r, "page") }
	case s.nativeSubtitle(id):
		return func(w http.ResponseWriter, r *http.Request) { s.serveSubtitlePlugin(w, r, "page") }
	case s.nativeOpenSubtitles(id):
		return func(w http.ResponseWriter, r *http.Request) { s.serveOpenSubtitlePlugin(w, r, "page") }
	case s.nativeIndexer(id):
		return func(w http.ResponseWriter, r *http.Request) { s.serveIndexerPlugin(w, r, "page") }
	default:
		return nil
	}
}

func (service pluginService) servePage(response http.ResponseWriter, request *http.Request) {
	service.pluginPage(response, request, strings.TrimSpace(request.PathValue("id")))
}

func (s pluginService) legacyPage(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	if err := r.ParseForm(); err != nil {
		writeAPIError(w, 400, 400, "插件扩展页请求无效")
		return
	}
	if after := r.PostForm.Get("after"); after != "" {
		r = r.Clone(r.Context())
		q := r.URL.Query()
		q.Set("after", after)
		r.URL.RawQuery = q.Encode()
	}
	s.pluginPage(pluginFormPageWriter{w}, r, strings.TrimSpace(r.PostForm.Get("id")))
}

func (s pluginService) pluginPage(w http.ResponseWriter, r *http.Request, id string) {
	w.Header().Set("Cache-Control", "private, no-store")
	if _, ok := requireServiceToken(w, r); !ok {
		return
	}
	if !pluginIDPattern.MatchString(id) {
		writeAPIError(w, 400, 400, "插件编号无效")
		return
	}
	if s.system == nil || s.auth == nil {
		writeAPIError(w, 503, 503, "请连接可访问插件数据的 Go 服务")
		return
	}
	if handler := s.pageHandler(id); handler != nil {
		r.SetPathValue("id", id)
		handler(w, r)
		return
	}
	if admin, ok := s.catalogReader(w, r); ok {
		s.writeUnavailablePlugin(w, r, id, admin)
	}
}

func (service pluginService) deletePageRecord(response http.ResponseWriter, request *http.Request) {
	if service.helper != nil && request.PathValue("id") == helperID {
		writeAPIError(response, 400, 400, "下载器助手扩展页只支持查看")
		return
	}
	if _, ok := requireServiceToken(response, request); !ok {
		return
	}
	id := strings.TrimSpace(request.PathValue("id"))
	confirmationMode := pluginPageDeleteConfirmation[id]
	if confirmationMode == "" {
		writeAPIError(response, http.StatusNotFound, 404, "plugin page action is not available")
		return
	}
	var input pluginPageActionRequest
	if !decodeServiceRequest(response, request, &input, "invalid plugin page action request") {
		return
	}
	input.RecordID = strings.TrimSpace(input.RecordID)
	if !validPluginPageRecordID(id, input.RecordID) {
		writeAPIError(response, http.StatusBadRequest, 400, "invalid plugin page record id")
		return
	}
	if confirmationMode == "typeRecordId" && input.Confirmation != input.RecordID {
		writeAPIError(response, http.StatusBadRequest, 400, "plugin page confirmation does not match")
		return
	}
	service.removePageRecord(response, request, id, input)
}

// The original page action API only supports three history plugins and the
// media archive. All four operate on the data host that verified the account.
func (s pluginService) removePageRecord(w http.ResponseWriter, r *http.Request, id string, input pluginPageActionRequest) {
	switch {
	case s.nativeArchivePage(id):
		s.removeArchiveRecord(w, r, input.RecordID, input.Confirmation, input.Proof)
	case s.nativeSubscriptionHistory(id):
		s.removeSubscriptionHistory(w, r, id, input.RecordID)
	default:
		writeAPIError(w, 503, 503, "请连接可访问插件数据和归档目录的 Go 服务")
	}
}

func (s pluginService) legacyPageAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeAPIError(w, 405, 405, "此接口仅接受 POST 请求")
		return
	}
	if _, ok := requireServiceToken(w, r); !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	if err := r.ParseForm(); err != nil {
		writeAPIError(w, 400, 400, "插件扩展页请求无效")
		return
	}
	id := strings.TrimSpace(r.PostForm.Get("id"))
	if pluginPageDeleteConfirmation[id] == "" {
		if s.nativeFeedPlugin(id) && (id == autoSubID || id == diskID || id == helperID || id == "IYUUAutoSeed") {
			writeAPIError(w, 400, 400, "此扩展页只支持查看")
			return
		}
		if s.unavailablePlugin(w, r, id) {
			return
		}
		writeAPIError(w, 400, 400, "此扩展页没有可执行的记录操作")
		return
	}
	if r.PostForm.Get("action") != "delete" {
		writeAPIError(w, 400, 400, "不支持的插件扩展页操作")
		return
	}
	s.removePageRecord(w, r, id, pluginPageActionRequest{
		RecordID: r.PostForm.Get("record_id"), Confirmation: r.PostForm.Get("confirmation"), Proof: r.PostForm.Get("proof"),
	})
}

func validPluginPageRecordID(pluginID, recordID string) bool {
	if pluginID == "MediaLibraryArchive" {
		return mediaarchive.ValidName(recordID)
	}
	return pluginPageDeleteConfirmation[pluginID] == "confirm" && pluginPageRecordIDPattern.MatchString(recordID)
}

func cleanPluginPageText(value any, limit int) string {
	return pluginpage.CleanText(text(value), limit)
}

// The legacy form endpoint uses snake-case action keys; the React client
// consumes the typed page directly. Both expose the same rows and cursor.
func writeNativeRecordPage(w http.ResponseWriter, data pluginPageData) {
	if output, ok := w.(interface{ writePage(pluginPageData) }); ok {
		output.writePage(data)
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": data})
}

type pluginFormPageWriter struct{ http.ResponseWriter }

func (w pluginFormPageWriter) writePage(data pluginPageData) {
	tables := make([]any, 0, len(data.Tables))
	for _, table := range data.Tables {
		actions := make([]any, len(table.RowActions))
		for i, a := range table.RowActions {
			if a != nil {
				action := map[string]string{"type": a.Type, "record_id": a.RecordID}
				if a.Proof != "" {
					action["proof"] = a.Proof
				}
				actions[i] = action
			}
		}
		tables = append(tables, map[string]any{"columns": table.Columns, "rows": table.Rows, "row_actions": actions})
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": map[string]any{"title": data.Title, "sections": data.Sections, "tables": tables, "actions_omitted": data.ActionsOmitted, "nextCursor": data.NextCursor}})
}
