package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/wordconfig"
)

func (api customWordsAPI) share(ctx context.Context, fields url.Values, action string) (int, map[string]any) {
	if action == "item/export" {
		values := []string{}
		if raw := fields.Get("ids_info"); raw != "" {
			values = strings.Split(raw, "@")
		}
		selection, err := parseWordSelection(values)
		if err != nil {
			return wordError(400, "识别词选择无效")
		}
		code, err := api.store.Export(ctx, selection, fields.Get("note"))
		if err != nil {
			return wordError(400, "识别词导出失败")
		}
		return 200, map[string]any{"code": 0, "string": code}
	}
	groups, note, err := wordconfig.ParseShare(fields.Get("import_code"))
	if err != nil {
		return wordError(400, "识别词分享代码无效")
	}
	if action == "item/analyse" {
		keys := make([]string, 0, len(groups))
		for key := range groups {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		result := []map[string]any{}
		for _, key := range keys {
			group := groups[key]
			name, link := group.Title, ""
			if group.Year != "" {
				name += "（" + group.Year + "）"
			}
			if group.TMDBID > 0 {
				kind := "tv"
				if group.Type == 1 {
					kind = "movie"
				}
				link = "https://www.themoviedb.org/" + kind + "/" + strconv.FormatInt(group.TMDBID, 10)
			}
			var seasons any = group.Seasons
			if group.Seasons == 0 {
				seasons = ""
			}
			result = append(result, map[string]any{"id": group.ID, "name": name, "link": link, "type": group.Type, "seasons": seasons, "words": group.Words})
		}
		return 200, map[string]any{"code": 0, "groups": result, "note_string": note}
	}
	values := fields["ids_info"]
	if len(values) == 1 && strings.HasPrefix(strings.TrimSpace(values[0]), "[") {
		if err := json.Unmarshal([]byte(values[0]), &values); err != nil {
			return wordError(400, "识别词选择无效")
		}
	}
	selection, err := parseWordSelection(values)
	if err == nil {
		err = api.store.Import(ctx, groups, selection)
	}
	if err != nil {
		if errors.Is(err, wordconfig.ErrDuplicate) {
			return 200, map[string]any{"code": 1, "msg": "识别词已存在"}
		} else if errors.Is(err, wordconfig.ErrInvalidShare) {
			return wordError(400, "识别词选择或分享代码无效")
		} else {
			return wordError(502, "识别词导入失败")
		}
	}
	return 200, map[string]any{"code": 0, "msg": ""}
}

func parseWordSelection(values []string) ([]wordconfig.Selection, error) {
	if len(values) > wordconfig.MaxShareEntries {
		return nil, wordconfig.ErrInvalidShare
	}
	result := []wordconfig.Selection{}
	for _, value := range values {
		parts := strings.Split(value, "_")
		if len(parts) != 2 {
			return nil, wordconfig.ErrInvalidShare
		}
		groupID, groupErr := strconv.ParseInt(parts[0], 10, 64)
		wordID, wordErr := strconv.ParseInt(parts[1], 10, 64)
		if groupErr != nil || wordErr != nil || groupID != -1 && groupID <= 0 || wordID <= 0 {
			return nil, wordconfig.ErrInvalidShare
		}
		result = append(result, wordconfig.Selection{GroupID: groupID, WordID: wordID})
	}
	return result, nil
}
