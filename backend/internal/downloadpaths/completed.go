package downloadpaths

import (
	"path/filepath"
	"slices"
	"strings"
)

// Task carries only the fields used by the classic post-download scan.
type Task struct {
	ID, Directory, Name, Content, Tags string
	Labels                             []string
}

type Completed struct {
	ID     string    `json:"id"`
	Path   string    `json:"path"`
	Labels *[]string `json:"tags,omitempty"`
}

func completedTasks(client, tag string, matchPath bool, rules []Rule, tasks []Task) []Completed {
	result := []Completed{}
	for _, task := range tasks {
		if task.ID == "" || task.Directory == "" {
			continue
		}
		dir := normalizedPath(task.Directory)
		name := normalizedPath(task.Name)
		entry := Completed{ID: task.ID}
		switch client {
		case "qbittorrent":
			if strings.Contains(task.Tags, "已整理") || tag != "" && !strings.Contains(task.Tags, tag) {
				continue
			}
			if task.Content != "" {
				rel, err := filepath.Rel(dir, normalizedPath(task.Content))
				if err != nil {
					continue
				}
				name = rel
			}
		case "transmission":
			if slices.Contains(task.Labels, "已整理") || tag != "" && !slices.Contains(task.Labels, tag) {
				continue
			}
			entry.Labels = &task.Labels
		}
		if !safeRelative(name) {
			continue
		}
		location := Map(task.Directory, rules)
		if matchPath && !location.Matched {
			continue
		}
		root := normalizedPath(location.Path)
		entry.Path = filepath.ToSlash(filepath.Join(root, name))
		result = append(result, entry)
	}
	return result
}
