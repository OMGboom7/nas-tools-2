package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/wordconfig"
)

var wordPageActions = map[string]string{
	"get_customwords":                  "list",
	"add_custom_word_group":            "group/add",
	"delete_custom_word_group":         "group/delete",
	"add_or_edit_custom_word":          "item/update",
	"get_custom_word":                  "item/info",
	"delete_custom_words":              "selection/delete",
	"check_custom_words":               "selection/status",
	"export_custom_words":              "item/export",
	"analyse_import_custom_words_code": "item/analyse",
	"import_custom_words":              "item/import",
}

func wordPageFields(in io.Reader) (url.Values, error) {
	var data map[string]any
	limited := &io.LimitedReader{R: in, N: (2 << 20) + 1}
	dec := json.NewDecoder(limited)
	dec.UseNumber()
	if err := dec.Decode(&data); err != nil && err != io.EOF || dec.Decode(new(any)) != io.EOF || limited.N == 0 {
		return nil, errors.New("识别词请求格式错误")
	}
	fields := url.Values{}
	for key, v := range data {
		if v == nil {
			continue
		}
		list, ok := v.([]any)
		if !ok {
			list = []any{v}
		} else if key != "ids_info" {
			return nil, errors.New("识别词字段格式错误")
		}
		for _, item := range list {
			switch item.(type) {
			case string, json.Number:
				fields.Add(key, text(item))
			default:
				return nil, errors.New("识别词字段格式错误")
			}
		}
	}
	return fields, nil
}

func (api customWordsAPI) wordPageResult(ctx context.Context, action string, in io.Reader) (int, map[string]any) {
	fields, err := wordPageFields(in)
	if err != nil {
		return wordError(400, err.Error())
	}
	if action == "item/update" && fields.Get("id") == "" {
		fields.Set("id", "0")
	}
	if action == "process" {
		_, words, err := api.store.List(ctx)
		if err != nil {
			return wordError(503, "无法读取识别词")
		}
		result := map[string]any{"code": 0}
		for _, key := range []string{"title", "subtitle"} {
			if key == "subtitle" && fields.Get(key) == "" {
				continue
			}
			processed, err := wordconfig.ProcessWords(ctx, fields.Get(key), words)
			if err != nil {
				return wordError(400, "无法应用识别词")
			}
			result[key] = processed
		}
		return 200, result
	}
	return api.wordResult(ctx, action, fields)
}

func (api customWordsAPI) wordHandler(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !api.wordAuthorized(w, r, action) {
			return
		}
		status, result := api.wordPageResult(r.Context(), action, r.Body)
		writeJSON(w, status, result)
	}
}

func WordPageCommand(ctx context.Context, path, cmd string, in io.Reader, out io.Writer) error {
	action := wordPageActions[cmd]
	switch cmd {
	case "process":
		action = cmd
	case "form-delete":
		action = "item/delete"
	case "form-status":
		action = "item/status"
	}
	if action == "" {
		return errors.New("未知识别词操作")
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	store, err := wordconfig.Open((config.Application{Path: path}).UserDatabasePath())
	if err != nil {
		return err
	}
	defer store.Close()
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	api := customWordsAPI{store: store, config: config.NewStore(path), transport: http.DefaultTransport}
	_, result := api.wordPageResult(ctx, action, in)
	return json.NewEncoder(out).Encode(result)
}
