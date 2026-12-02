//go:build !windows

package hardlinks

import (
	"context"
	"strings"
)

// Match the classic POSIX default when the user omits a search directory.
func defaultSearch(ctx context.Context, targets []target) ([][]Link, error) {
	root := "/" + strings.Split(strings.TrimPrefix(targets[0].path, "/"), "/")[0]
	for _, t := range targets {
		if !inside(root, t.path, true) {
			return nil, nil
		}
	}
	if targets[0].path == root {
		result := make([][]Link, len(targets))
		for i := range result {
			result[i] = []Link{}
		}
		return result, nil
	}
	return scanDirectory(ctx, targets, root)
}
