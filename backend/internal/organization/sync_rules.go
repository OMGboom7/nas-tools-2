package organization

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/regexcompat"
	"github.com/dlclark/regexp2"
)

type SyncRules struct{ paths, files *regexp2.Regexp }

func CompileSyncRules(media map[string]any) (SyncRules, error) {
	r := SyncRules{}
	for _, rule := range []struct {
		key string
		out **regexp2.Regexp
	}{{"ignored_paths", &r.paths}, {"ignored_files", &r.files}} {
		value := media[rule.key]
		if value == nil {
			continue
		}
		pattern, ok := value.(string)
		if !ok || len(pattern) > 4096 {
			return r, ErrState
		}
		if pattern == "" {
			continue
		}
		compiled, err := regexcompat.Compile(strings.ReplaceAll(strings.TrimSuffix(pattern, ";"), ";", "|"), regexp2.None)
		if err != nil {
			return r, err
		}
		*rule.out = compiled
	}
	return r, nil
}
func (rules SyncRules) Ignored(ctx context.Context, target string) (bool, error) {
	for _, item := range []struct {
		pattern *regexp2.Regexp
		value   string
	}{{rules.paths, filepath.Dir(target)}, {rules.files, filepath.Base(target)}} {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if item.pattern == nil {
			continue
		}
		match, err := item.pattern.MatchString(item.value)
		if err != nil {
			return false, err
		}
		if match {
			return true, nil
		}
	}
	return false, ctx.Err()
}
