package httpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"strings"
	"time"
)

func (api downloaderConfigurationAPI) testClient(ctx context.Context, form url.Values, classic bool) (map[string]any, *filterFailure) {
	downloaderType := strings.ToLower(strings.TrimSpace(form.Get("type")))
	var configuration map[string]any
	raw := form.Get("config")
	if len(raw) > 1<<20 {
		return nil, &filterFailure{400, "下载器配置过大"}
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&configuration); err != nil || configuration == nil {
		return nil, &filterFailure{400, "下载器配置格式错误"}
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, &filterFailure{400, "下载器配置格式错误"}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	check := nativeDownloaderCheck
	if classic {
		check = nativeSavedDownloaderCheck
	}
	handled, checkErr, _ := check(ctx, downloaderType, configuration, api.client.Transport)
	if handled {
		code := 0
		if checkErr != nil {
			code = 1
		}
		return map[string]any{"code": code, "success": checkErr == nil}, nil
	}
	return nil, &filterFailure{400, "不支持的下载器类型"}
}
