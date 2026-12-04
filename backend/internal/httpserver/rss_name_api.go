package httpserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/filterconfig"
	"github.com/0xforee/nas-tools/backend/internal/mediaserver"
	"github.com/0xforee/nas-tools/backend/internal/regexcompat"
	"github.com/0xforee/nas-tools/backend/internal/rsstaskconfig"
	"github.com/dlclark/regexp2"
)

type rssNameAPI struct {
	tasks       *rsstaskconfig.Store
	filters     *filterconfig.Store
	recognition mediaNameAPI
}

func (api rssNameAPI) serveHTTP(response http.ResponseWriter, request *http.Request) {
	if api.tasks == nil || api.filters == nil {
		writeAPIError(response, 503, 503, "native RSS recognition is unavailable")
		return
	}
	request.Body = http.MaxBytesReader(response, request.Body, 256<<10)
	if err := request.ParseForm(); err != nil {
		writeAPIError(response, 400, 400, "invalid RSS name test request")
		return
	}
	status, reply := api.testTitle(request.Context(), request.Form.Get("taskid"), request.Form.Get("title"))
	writeJSON(response, status, reply)
}

func (api rssNameAPI) testTitle(parent context.Context, taskID, title string) (int, map[string]any) {
	id, err := strconv.ParseInt(taskID, 10, 64)

	if err != nil || id <= 0 || strings.TrimSpace(title) == "" || len(title) > 64<<10 {
		return rssFailure(400, "invalid RSS name test parameters")
	}
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	task, err := api.tasks.Get(ctx, id)
	if err != nil {
		status := 500
		if errors.Is(err, rsstaskconfig.ErrNotFound) {
			status = 404
		}
		return rssFailure(status, "RSS task is unavailable")
	}
	result, failure := api.recognition.recognizeKind(ctx, title, "", "")
	if failure != nil {
		return rssFailure(failure.status, failure.message)
	}
	if result == nil {
		return 200, map[string]any{"code": 0, "data": map[string]any{"name": "无法识别"}}
	}
	matched := true
	for _, condition := range []struct {
		pattern string
		exclude bool
	}{{task.Include, false}, {task.Exclude, true}} {
		if condition.pattern == "" {
			continue
		}
		if len(condition.pattern) > 16<<10 {
			return rssFailure(422, "RSS condition too large")
		}
		compiled, err := regexcompat.Compile(condition.pattern, regexp2.IgnoreCase)
		if err != nil {
			return rssFailure(422, "invalid RSS condition")
		}
		match, err := compiled.MatchString(text(result.data["rev_string"]))
		if err != nil {
			return rssFailure(422, "RSS condition matching failed")
		}
		matched = matched && (match != condition.exclude)
	}
	group := int64(0)
	if task.Uses == "D" && task.Filter != "" {
		group, err = strconv.ParseInt(task.Filter, 10, 64)
		if err != nil || group < -1 {
			return rssFailure(422, "invalid RSS rule group")
		}
	}
	filter, err := api.filters.Match(ctx, group, filterconfig.TorrentMetadata{Title: text(result.data["rev_string"]), Movie: result.kind == "movie", Episodes: result.meta.Episodes.Count})
	if err != nil {
		return rssFailure(422, "RSS rule matching failed")
	}
	matched = matched && filter.Matched
	coverage, err := api.recognition.service.nativeMediaExistence(ctx, result.meta, result.detail, result.kind, result.libraryCategory)
	if err != nil {
		status, message := 502, "media inventory lookup failed"
		if errors.Is(err, errLocalMediaUnavailable) {
			status, message = 503, "media server or local media directories must be configured"
		}
		if errors.Is(err, mediaserver.ErrUnknownCoverage) {
			status, message = 422, "season episode totals are unavailable"
		}
		return rssFailure(status, message)
	}
	result.data["match_flag"], result.data["exist_flag"] = matched, coverage.Complete
	return 200, map[string]any{"code": 0, "data": result.data}
}
