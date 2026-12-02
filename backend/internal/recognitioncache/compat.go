package recognitioncache

import (
	"context"
	"encoding/json"
	"io"
)

// These are the actions emitted by the original cache page and REST clients.
const (
	ModifyTitle = "modify_tmdb_cache"
	DeleteEntry = "delete_tmdb_cache"
	ClearCache  = "clear_tmdb_cache"
)

func IsCacheAction(action string) bool {
	return action == ModifyTitle || action == DeleteEntry || action == ClearCache
}

type LegacyFields struct {
	Key      string `json:"key"`
	Title    string `json:"title"`
	CacheKey string `json:"cache_key"`
}

type LegacyResult struct {
	Code    int    `json:"code"`
	Message string `json:"msg,omitempty"`
}

func readLegacyFields(in io.Reader) (LegacyFields, error) {
	var fields LegacyFields
	limited := &io.LimitedReader{R: in, N: (256 << 10) + 1}
	d := json.NewDecoder(limited)
	if d.Decode(&fields) != nil || d.Decode(new(any)) != io.EOF || limited.N == 0 {
		return fields, ErrRequest
	}
	return fields, nil
}

// Legacy callers select a key without a previously observed revision. Run
// changes that key in one write transaction, shared with the React editor.
func RunLegacyAction(ctx context.Context, dbPath, action string, fields LegacyFields) (LegacyResult, error) {
	var op string
	q := Request{}
	switch action {
	case ModifyTitle:
		if fields.Key == "" {
			return LegacyResult{1, "缓存条目已不存在"}, nil
		}
		op, q.Key, q.Title = "rename", fields.Key, fields.Title
	case DeleteEntry:
		if fields.CacheKey == "" {
			return LegacyResult{}, nil
		}
		op, q.Key = "delete", fields.CacheKey
	case ClearCache:
		op = "clear"
	default:
		return LegacyResult{}, ErrRequest
	}
	result, err := Run(ctx, dbPath, op, q, false)
	if err != nil {
		return LegacyResult{}, err
	}
	if action == ModifyTitle && result == nil {
		return LegacyResult{1, "缓存条目已不存在"}, nil
	}
	return LegacyResult{}, nil
}
