package httpserver

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (service subscriptionService) serveCompatSubscriptionHistoryRedo(response http.ResponseWriter, request *http.Request) {
	if _, ok := requireServiceToken(response, request); !ok {
		return
	}
	request.Body = http.MaxBytesReader(response, request.Body, 8<<10)
	if err := request.ParseForm(); err != nil {
		writeAPIError(response, http.StatusBadRequest, 400, "invalid subscription history request")
		return
	}
	kind := strings.ToUpper(strings.TrimSpace(request.PostForm.Get("type")))
	if kind != "MOV" && kind != "TV" {
		writeAPIError(response, http.StatusBadRequest, 400, "invalid subscription history type")
		return
	}
	service.serveNativeSubscriptionHistoryRedo(response, request, kind, request.PostForm.Get("rssid"), true)
}

func (service subscriptionService) serveNativeSubscriptionHistoryRedo(response http.ResponseWriter, request *http.Request, kind, rawID string, compat bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(rawID), 10, 64)
	if err != nil || id <= 0 {
		writeAPIError(response, http.StatusBadRequest, 400, "valid history ID is required")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 20*time.Second)
	defer cancel()
	request.Body = http.MaxBytesReader(response, request.Body, 8<<10)
	if request.ParseForm() != nil {
		writeAPIError(response, 400, 400, "invalid history request")
		return
	}
	status, result := service.redoSubscriptionHistory(ctx, kind, id, request.PostForm.Get("request_id"), compat)
	writeJSON(response, status, result)
}

func (service subscriptionService) redoSubscriptionHistory(ctx context.Context, kind string, id int64, requestID string, compat bool) (int, map[string]any) {
	batch, lookupErr := service.fuzzyHistoryBatch(ctx, kind, id)
	if lookupErr != nil {
		return 409, map[string]any{"code": 409, "success": false, "message": "original fuzzy history linkage could not be established"}
	}
	if batch != "" {

		if requestID == "" {
			requestID = fuzzyDigest([]any{"legacy-fuzzy-history-restore", batch, id})[:32]
		}
		created, err := restoreFuzzyRule(ctx, service, batch, requestID, id)
		if errors.Is(err, errSubscriptionAlreadyExists) {
			return 409, map[string]any{"code": 9, "success": false, "message": "订阅已存在"}
		}
		if err != nil {
			return 409, map[string]any{"code": 409, "success": false, "message": "original fuzzy rule could not be restored without overwriting current data"}
		}
		return 200, map[string]any{"code": 0, "success": true, "message": "原模糊规则已恢复，执行授权保持关闭", "data": map[string]any{"id": strconv.FormatInt(created, 10)}}
	}
	created, handled, restoreErr := service.restoreEditionHistory(ctx, kind, id, requestID)
	if handled || restoreErr != nil {
		if errors.Is(restoreErr, errSubscriptionAlreadyExists) {
			return 409, map[string]any{"code": 9, "success": false, "message": "订阅已存在"}
		}
		if restoreErr != nil {
			return 409, map[string]any{"code": 409, "success": false, "message": "original edition rule could not be restored without overwriting current data"}
		}
		return 200, map[string]any{"code": 0, "success": true, "message": "原洗版订阅配置已恢复并排队，未直接提交下载", "data": map[string]any{"id": strconv.FormatInt(created, 10)}}
	}
	input, err := service.nativeHistorySubscriptionInput(ctx, kind, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return http.StatusNotFound, map[string]any{"code": 404, "success": false, "message": "subscription history not found"}
		}
		return http.StatusBadGateway, map[string]any{"code": 502, "success": false, "message": "subscription history is unavailable"}
	}
	if err := service.applyCompatSubscriptionDefaults(ctx, &input); err != nil {
		return http.StatusBadGateway, map[string]any{"code": 502, "success": false, "message": "default subscription settings are unavailable"}
	}
	if message := validateSubscription(&input); message != "" {
		return http.StatusBadRequest, map[string]any{"code": 400, "success": false, "message": message}
	}
	if input.MediaID == "" || strings.HasPrefix(input.MediaID, "BG:") || strings.HasPrefix(input.MediaID, "DB:") {
		input, err = service.resolveNativeSubscriptionInput(ctx, input)
		if err != nil {
			return http.StatusBadGateway, map[string]any{"code": 502, "success": false, "message": "TMDB subscription search is unavailable"}
		}
		if input.MediaID == "" {
			return http.StatusNotFound, map[string]any{"code": 404, "success": false, "message": "matching media was not found"}
		}
	}
	metadata, err := service.fetchNativeSubscriptionMetadata(ctx, input)
	if err != nil {
		return http.StatusBadGateway, map[string]any{"code": 502, "success": false, "message": "TMDB subscription metadata is unavailable"}
	}
	subscriptionID, err := service.upsertNativeSubscription(ctx, input, metadata)
	if err != nil {
		if errors.Is(err, errSubscriptionAlreadyExists) {
			return http.StatusConflict, map[string]any{"code": 9, "success": false, "msg": "订阅已存在"}
		}
		return http.StatusBadGateway, map[string]any{"code": 502, "success": false, "message": "subscription storage is unavailable"}
	}
	if compat {
		return http.StatusOK, map[string]any{"code": 0, "success": true, "msg": "添加订阅成功"}
	}
	return http.StatusOK, map[string]any{"code": 0, "success": true, "message": "添加订阅成功", "data": map[string]any{"id": strconv.FormatInt(subscriptionID, 10)}}
}

func (service subscriptionService) nativeHistorySubscriptionInput(ctx context.Context, kind string, id int64) (subscriptionUpsertRequest, error) {
	input := subscriptionUpsertRequest{Type: kind}
	database, err := service.openNativeSubscriptionDatabase(ctx)
	if err != nil {
		return input, err
	}
	defer database.Close()
	var tableExists int
	if err := database.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='RSS_HISTORY')").Scan(&tableExists); err != nil {
		return input, err
	}
	if tableExists == 0 {
		return input, sql.ErrNoRows
	}
	var name, year, mediaID, season sql.NullString
	var total, start sql.NullInt64
	err = database.QueryRowContext(ctx, "SELECT NAME,YEAR,TMDBID,SEASON,TOTAL,START FROM RSS_HISTORY WHERE ID=? AND TYPE=?", id, kind).
		Scan(&name, &year, &mediaID, &season, &total, &start)
	if err != nil {
		return input, err
	}
	input.Name, input.Year, input.MediaID = name.String, year.String, mediaID.String
	input.Season = strings.TrimPrefix(strings.ToUpper(season.String), "S")
	if total.Valid {
		value := int(total.Int64)
		input.TotalEpisodes = &value
	}
	if start.Valid {
		value := int(start.Int64)
		input.CurrentEpisode = &value
	}
	return input, nil
}
